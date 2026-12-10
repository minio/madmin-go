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
// along with this program.  If not, see <http://www.gnu.org/licenses/>.

package madmin

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

const filesIDQuotasReply = `{
  "name": "carol", "exportID": 4, "graceBytesSecs": 604800, "graceInodesSecs": 60,
  "quotas": [
    {"scope": "user", "id": 1000, "hardBytes": 10737418240, "softBytes": 8589934592,
     "hardInodes": 7000, "softInodes": 6000, "usedBytes": 9126805504, "usedInodes": 6500,
     "graceBytesEnds": "2026-06-04T20:00:00Z", "graceInodesEnds": "2026-06-05T08:30:00Z"}
  ]
}`

// TestFilesExportIDQuotasRequest verifies the path FilesExportIDQuotas sends
// and that it decodes a reply in the Files admin API's keys.
func TestFilesExportIDQuotasRequest(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, filesIDQuotasReply)
	client := newFilesExportsTestClient(t, server.URL)

	got, err := client.FilesExportIDQuotas(context.Background(), "a b")
	if err != nil {
		t.Fatalf("FilesExportIDQuotas: %v", err)
	}
	req := (*seen)[0]
	if req.method != http.MethodGet || req.rawPath != "/minio/admin/files/v1/exports/a%20b/quotas" {
		t.Errorf("sent %s %s", req.method, req.rawPath)
	}
	bytesEnds := time.Date(2026, 6, 4, 20, 0, 0, 0, time.UTC)
	inodesEnds := time.Date(2026, 6, 5, 8, 30, 0, 0, time.UTC)
	if got.Name != "carol" || got.ExportID != 4 || got.GraceBytesSecs != 604800 ||
		got.GraceInodesSecs != 60 || len(got.Quotas) != 1 {
		t.Fatalf("decoded %+v", got)
	}
	q := got.Quotas[0]
	if q.Scope != FilesQuotaUser || q.ID != 1000 ||
		q.HardBytes != 10737418240 || q.SoftBytes != 8589934592 ||
		q.HardInodes != 7000 || q.SoftInodes != 6000 ||
		q.UsedBytes != 9126805504 || q.UsedInodes != 6500 ||
		q.GraceBytesEnds == nil || !q.GraceBytesEnds.Equal(bytesEnds) ||
		q.GraceInodesEnds == nil || !q.GraceInodesEnds.Equal(inodesEnds) {
		t.Errorf("decoded %+v", q)
	}
	if _, err := client.FilesExportIDQuotas(context.Background(), "stats"); err == nil {
		t.Error("FilesExportIDQuotas sent the reserved name stats")
	}
}

// TestSetFilesExportIDQuotaRequest verifies the path and body a change sends:
// only the limits it sets, so the others keep their values.
func TestSetFilesExportIDQuotaRequest(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, filesIDQuotasReply)
	client := newFilesExportsTestClient(t, server.URL)

	hardBytes, softBytes, hardInodes, softInodes := uint64(5000), uint64(0), uint64(100), uint64(90)
	_, err := client.SetFilesExportIDQuota(context.Background(), "4", FilesQuotaGroup, 50, FilesIDQuotaChange{
		HardBytes: &hardBytes, SoftBytes: &softBytes, HardInodes: &hardInodes, SoftInodes: &softInodes,
	})
	if err != nil {
		t.Fatalf("SetFilesExportIDQuota: %v", err)
	}
	req := (*seen)[0]
	if req.method != http.MethodPut || req.rawPath != "/minio/admin/files/v1/exports/4/quotas/group/50" ||
		string(req.body) != `{"hardBytes":5000,"softBytes":0,"hardInodes":100,"softInodes":90}` {
		t.Errorf("sent %s %s %s", req.method, req.rawPath, req.body)
	}

	_, err = client.SetFilesExportIDQuota(context.Background(), "4", FilesQuotaGroup, 50,
		FilesIDQuotaChange{HardInodes: &hardInodes})
	if err != nil {
		t.Fatalf("SetFilesExportIDQuota: %v", err)
	}
	if body := string((*seen)[1].body); body != `{"hardInodes":100}` {
		t.Errorf("a change of one limit sent %s", body)
	}
}

// TestFilesIDQuotaWritesRepeatUnknown verifies that the quota and project
// writes are repeated after an answer that leaves their outcome unknown: they
// set absolute values, so a repeat cannot apply them twice.
func TestFilesIDQuotaWritesRepeatUnknown(t *testing.T) {
	saved := MaxRetry
	MaxRetry = 2
	t.Cleanup(func() { MaxRetry = saved })

	one := uint64(1)
	writes := map[string]func(*AdminClient) error{
		"id quota": func(c *AdminClient) error {
			_, err := c.SetFilesExportIDQuota(context.Background(), "4", FilesQuotaUser, 1000, FilesIDQuotaChange{HardBytes: &one})
			return err
		},
		"grace": func(c *AdminClient) error {
			_, err := c.SetFilesExportQuotaGrace(context.Background(), "4", FilesQuotaGraceChange{BytesSecs: &one})
			return err
		},
		"project": func(c *AdminClient) error {
			_, err := c.SetFilesExportProject(context.Background(), "4", "/teamA", 7)
			return err
		},
	}
	for name, write := range writes {
		server, sent, _ := newFilesScriptedServer(t, filesScriptedReply{}, filesScriptedReply{http.StatusGatewayTimeout, `gateway timeout`},
			filesScriptedReply{http.StatusOK, filesIDQuotasReply})
		if err := write(newFilesExportsTestClient(t, server.URL)); err != nil {
			t.Errorf("%s: %v, want success on the repeat", name, err)
		}
		if sent.Load() != 2 {
			t.Errorf("%s: %d requests, want 2", name, sent.Load())
		}
	}
}

// TestSetFilesExportQuotaGraceRequest verifies the path and body of a grace
// change.
func TestSetFilesExportQuotaGraceRequest(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, filesIDQuotasReply)
	client := newFilesExportsTestClient(t, server.URL)

	bytesSecs, inodesSecs := uint64(259200), uint64(3600)
	if _, err := client.SetFilesExportQuotaGrace(context.Background(), "carol",
		FilesQuotaGraceChange{BytesSecs: &bytesSecs, InodesSecs: &inodesSecs}); err != nil {
		t.Fatalf("SetFilesExportQuotaGrace: %v", err)
	}
	req := (*seen)[0]
	if req.method != http.MethodPut || req.rawPath != "/minio/admin/files/v1/exports/carol/quotas/grace" ||
		string(req.body) != `{"bytesSecs":259200,"inodesSecs":3600}` {
		t.Errorf("sent %s %s %s", req.method, req.rawPath, req.body)
	}

	if _, err := client.SetFilesExportQuotaGrace(context.Background(), "carol",
		FilesQuotaGraceChange{InodesSecs: &inodesSecs}); err != nil {
		t.Fatalf("SetFilesExportQuotaGrace: %v", err)
	}
	if body := string((*seen)[1].body); body != `{"inodesSecs":3600}` {
		t.Errorf("a change of one period sent %s", body)
	}
}

// TestSetFilesExportIDQuotaScopePaths verifies that each scope is sent as its
// own path segment.
func TestSetFilesExportIDQuotaScopePaths(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, filesIDQuotasReply)
	client := newFilesExportsTestClient(t, server.URL)

	one := uint64(1)
	for i, scope := range []FilesQuotaScope{FilesQuotaUser, FilesQuotaGroup, FilesQuotaProject} {
		if _, err := client.SetFilesExportIDQuota(context.Background(), "4", scope, 7, FilesIDQuotaChange{HardBytes: &one}); err != nil {
			t.Fatalf("%s: %v", scope, err)
		}
		want := "/minio/admin/files/v1/exports/4/quotas/" + map[FilesQuotaScope]string{
			FilesQuotaUser: "user", FilesQuotaGroup: "group", FilesQuotaProject: "project",
		}[scope] + "/7"
		if got := (*seen)[i].rawPath; got != want {
			t.Errorf("%s: sent %s, want %s", scope, got, want)
		}
	}
}

// TestFilesIDQuotaChangesAreCheckedLocally verifies what is refused before a
// request is sent: an unknown scope, a change that sets nothing and the
// reserved export name stats.
func TestFilesIDQuotaChangesAreCheckedLocally(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, filesIDQuotasReply)
	client := newFilesExportsTestClient(t, server.URL)
	one := uint64(1)
	ctx := context.Background()
	if _, err := client.SetFilesExportIDQuota(ctx, "4", "robot", 1, FilesIDQuotaChange{HardBytes: &one}); err == nil {
		t.Error("an unknown scope was sent")
	}
	if _, err := client.SetFilesExportIDQuota(ctx, "4", FilesQuotaUser, 1, FilesIDQuotaChange{}); err == nil {
		t.Error("a change that sets nothing was sent")
	}
	if _, err := client.SetFilesExportQuotaGrace(ctx, "4", FilesQuotaGraceChange{}); err == nil {
		t.Error("a grace change that sets nothing was sent")
	}
	if _, err := client.SetFilesExportIDQuota(ctx, "stats", FilesQuotaUser, 1, FilesIDQuotaChange{HardBytes: &one}); err == nil {
		t.Error("SetFilesExportIDQuota sent the reserved name stats")
	}
	if _, err := client.SetFilesExportQuotaGrace(ctx, "stats", FilesQuotaGraceChange{BytesSecs: &one}); err == nil {
		t.Error("SetFilesExportQuotaGrace sent the reserved name stats")
	}
	if len(*seen) != 0 {
		t.Errorf("%d requests sent", len(*seen))
	}
}

// TestFilesIDQuotasEncodesEmptyQuotas verifies a reply with no quotas lists [].
func TestFilesIDQuotasEncodesEmptyQuotas(t *testing.T) {
	b, err := json.Marshal(FilesIDQuotas{ExportID: 4})
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if q, ok := back["quotas"].([]any); !ok || len(q) != 0 {
		t.Errorf("encoded %s", b)
	}
}

// TestFilesProjectsEncodesEmptyProjects verifies a reply with no projects
// lists [].
func TestFilesProjectsEncodesEmptyProjects(t *testing.T) {
	b, err := json.Marshal(FilesProjects{ExportID: 4})
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if p, ok := back["projects"].([]any); !ok || len(p) != 0 {
		t.Errorf("encoded %s", b)
	}
}

// TestFilesExportProjectsRequests verifies the paths and body of the project
// calls, and that a bad path is refused before sending.
func TestFilesExportProjectsRequests(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, `{"name":"carol","exportID":4,
	  "projects":[{"path":"/teamA","project":7,"state":"running","inodes":256}]}`)
	client := newFilesExportsTestClient(t, server.URL)
	ctx := context.Background()

	got, err := client.SetFilesExportProject(ctx, "carol", "/teamA", 7)
	if err != nil {
		t.Fatalf("SetFilesExportProject: %v", err)
	}
	req := (*seen)[0]
	if req.method != http.MethodPut || req.rawPath != "/minio/admin/files/v1/exports/carol/projects" ||
		string(req.body) != `{"path":"/teamA","project":7}` {
		t.Errorf("sent %s %s %s", req.method, req.rawPath, req.body)
	}
	if len(got.Projects) != 1 || got.Projects[0].State != FilesProjectRunning || got.Projects[0].Inodes != 256 {
		t.Errorf("decoded %+v", got)
	}
	if _, err := client.SetFilesExportProject(ctx, "carol", "/a", 0); err != nil {
		t.Fatalf("project 0: %v", err)
	}
	if body := string((*seen)[1].body); body != `{"path":"/a","project":0}` {
		t.Errorf("project 0 sent %s", body)
	}
	if _, err := client.FilesExportProjects(ctx, "4"); err != nil {
		t.Fatalf("FilesExportProjects: %v", err)
	}
	if req := (*seen)[2]; req.method != http.MethodGet || req.rawPath != "/minio/admin/files/v1/exports/4/projects" {
		t.Errorf("sent %s %s", req.method, req.rawPath)
	}
	for _, bad := range []string{"teamA", "/a/../b", "/./a"} {
		if _, err := client.SetFilesExportProject(ctx, "carol", bad, 7); err == nil {
			t.Errorf("path %q was sent", bad)
		}
	}
	if len(*seen) != 3 {
		t.Errorf("%d requests sent", len(*seen))
	}
}
