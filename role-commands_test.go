//
// Copyright (c) 2015-2026 MinIO, Inc.
//
// This file is part of MinIO Object Storage stack
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as
// published by the Free Software Foundation, either version 3 of the
// License, or (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program. If not, see <http://www.gnu.org/licenses/>.
//

package madmin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testTrustPolicy = `{"Version":"2012-10-17","Statement":[]}`

func testRole() Role {
	return Role{
		Name:               "reader",
		Policies:           []string{"readonly", "diagnostics"},
		TrustPolicy:        json.RawMessage(testTrustPolicy),
		MaxSessionDuration: 3600,
		ConsoleEnabled:     true,
		Description:        "read only",
	}
}

func TestRoleCommands(t *testing.T) {
	const (
		roleJSON = `{"name":"reader","policies":["readonly","diagnostics"],"trustPolicy":` + testTrustPolicy +
			`,"maxSessionDuration":3600,"consoleEnabled":true,"description":"read only"}`
		arn      = "arn:minio:iam:us-east-1::role/custom/reader"
		infoJSON = `{"name":"reader","createDate":"2026-01-02T15:04:05Z","updateDate":"2026-02-03T15:04:05Z","arn":"` + arn + `"}`
	)
	info := RoleInfo{
		Role: Role{
			Name:       "reader",
			CreateDate: time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC),
			UpdateDate: time.Date(2026, 2, 3, 15, 4, 5, 0, time.UTC),
		},
		ARN: arn,
	}
	named := url.Values{"name": {"reader"}}

	type request struct {
		method, path, body string
		query              url.Values
	}
	for _, tc := range []struct {
		name  string
		reply string
		call  func(context.Context, *AdminClient) (any, error)
		want  request
		out   any
	}{
		{
			name: "AddRole",
			call: func(ctx context.Context, adm *AdminClient) (any, error) {
				return nil, adm.AddRole(ctx, testRole())
			},
			want: request{method: http.MethodPut, path: "/minio/admin/v4/add-role", query: named, body: roleJSON},
		},
		{
			name:  "InfoRole",
			reply: infoJSON,
			call: func(ctx context.Context, adm *AdminClient) (any, error) {
				return adm.InfoRole(ctx, "reader")
			},
			want: request{method: http.MethodGet, path: "/minio/admin/v4/info-role", query: named},
			out:  info,
		},
		{
			name:  "ListRoles",
			reply: "[" + infoJSON + "]",
			call: func(ctx context.Context, adm *AdminClient) (any, error) {
				return adm.ListRoles(ctx)
			},
			want: request{method: http.MethodGet, path: "/minio/admin/v4/list-roles", query: url.Values{}},
			out:  []RoleInfo{info},
		},
		{
			name: "RemoveRole",
			call: func(ctx context.Context, adm *AdminClient) (any, error) {
				return nil, adm.RemoveRole(ctx, "reader")
			},
			want: request{method: http.MethodDelete, path: "/minio/admin/v4/remove-role", query: named},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captured := make(chan request, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read body: %v", err)
				}
				captured <- request{method: r.Method, path: r.URL.Path, body: string(body), query: r.URL.Query()}
				_, _ = io.WriteString(w, tc.reply)
			}))
			defer server.Close()

			adm, err := New(strings.TrimPrefix(server.URL, "http://"), "access", "secret", false)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			out, err := tc.call(context.Background(), adm)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if got := <-captured; !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("request = %+v, want %+v", got, tc.want)
			}
			if !reflect.DeepEqual(out, tc.out) {
				t.Fatalf("result = %+v, want %+v", out, tc.out)
			}
		})
	}
}

func TestRoleJSONRoundTrip(t *testing.T) {
	dated := testRole()
	dated.CreateDate = time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	dated.UpdateDate = dated.CreateDate.Add(time.Hour)

	for _, role := range []Role{{Name: "empty"}, testRole(), dated} {
		data, err := json.Marshal(role)
		if err != nil {
			t.Fatalf("marshal %s: %v", role.Name, err)
		}
		var got Role
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("unmarshal %s: %v", data, err)
		}
		if !reflect.DeepEqual(got, role) {
			t.Fatalf("round trip = %+v, want %+v", got, role)
		}
	}

	data, err := json.Marshal(Role{Name: "empty"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(data) != `{"name":"empty"}` {
		t.Fatalf("unset fields must be omitted, got %s", data)
	}
}

func TestSRIAMItemRoleRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name string
		role json.RawMessage
	}{
		{"upsert", json.RawMessage(`{"name":"reader"}`)},
		{"delete", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := SRIAMItem{
				Type: SRIAMItemRole,
				Role: &SRRole{Name: "reader", Role: tc.role},
			}
			data, err := json.Marshal(item)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			var got SRIAMItem
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatalf("unmarshal %s: %v", data, err)
			}
			if got.Type != SRIAMItemRole || !reflect.DeepEqual(got.Role, item.Role) {
				t.Fatalf("round trip of %s = %q %+v, want %+v", data, got.Type, got.Role, item.Role)
			}
		})
	}
}

func TestSRStatusOptionsRoles(t *testing.T) {
	opts := SRStatusOptions{Roles: true, Entity: GetSREntityType("role"), EntityValue: "reader"}
	if !opts.IsEntitySet() {
		t.Fatal("role entity is not set")
	}
	q := opts.getURLValues()
	for k, want := range map[string]string{"roles": "true", "entity": "role", "entityvalue": "reader"} {
		if got := q.Get(k); got != want {
			t.Fatalf("%s = %q, want %q", k, got, want)
		}
	}
}
