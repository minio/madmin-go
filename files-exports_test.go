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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/minio/madmin-go/v4/filesaccess"
)

func newFilesExportsTestClient(t *testing.T, serverURL string) *AdminClient {
	t.Helper()
	client, err := New(mustParseHost(t, serverURL), "ak", "sk", false)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return client
}

// TestFilesExportsQueryRequest verifies the method, path and query the client
// sends, and that it decodes a JSON reply in the Files admin API's format.
//
// The ids travel as one comma-separated exportID value, and the order asked for
// is the order the reply documents, so both are asserted rather than the fact
// that a request arrived.
//
// The reply is a literal in the Files API's keys rather than one encoded from
// the Go types, so a renamed key fails here. Decoding ignores the case of a key,
// so TestFilesWireKeys checks the casing.
func TestFilesExportsQueryRequest(t *testing.T) {
	const reply = `{
		"results": [
			{
				"node": "10.0.0.1:9000",
				"reach": "serving",
				"socketPath": "/run/aistor-files.sock",
				"exports": [
					{"exportID": 9, "status": {"exportID": 9, "held": true, "epoch": 7, "ownerId": "o1", "usedBytes": 1024}},
					{"exportID": 4, "notHeld": true}
				]
			},
			{"node": "10.0.0.2:9000", "reach": "no-daemon", "detail": "no daemon"}
		],
		"count": 2,
		"total": 3,
		"unreachableNodes": [{"node": "10.0.0.3:9000", "detail": "context deadline exceeded"}]
	}`

	var (
		method string
		path   string
		query  url.Values
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, query = r.Method, r.URL.Path, r.URL.Query()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(reply))
	}))
	defer server.Close()

	got, err := newFilesExportsTestClient(t, server.URL).FilesExportsQuery(context.Background(), []uint64{9, 4})
	if err != nil {
		t.Fatalf("FilesExportsQuery: %v", err)
	}

	if method != http.MethodGet {
		t.Errorf("method = %s, want GET", method)
	}
	if wantPath := "/minio/admin/files/v1/nodes/exports"; path != wantPath {
		t.Errorf("path = %s, want %s", path, wantPath)
	}
	if ids := query.Get("exportID"); ids != "9,4" {
		t.Errorf("exportID = %q, want %q", ids, "9,4")
	}

	if got.Count != 2 || got.Total != 3 {
		t.Errorf("count/total = %d/%d, want 2/3", got.Count, got.Total)
	}
	if len(got.Results) != 2 {
		t.Fatalf("results = %d, want 2", len(got.Results))
	}
	if got.Results[0].Reach != FilesNodeServing || got.Results[1].Reach != FilesNodeNoDaemon {
		t.Errorf("reach = %q/%q, want %q/%q",
			got.Results[0].Reach, got.Results[1].Reach, FilesNodeServing, FilesNodeNoDaemon)
	}
	exports := got.Results[0].Exports
	if len(exports) != 2 {
		t.Fatalf("exports = %d, want 2", len(exports))
	}
	if exports[0].ExportID != 9 || exports[1].ExportID != 4 {
		t.Errorf("export ids = %d/%d, want 9/4", exports[0].ExportID, exports[1].ExportID)
	}
	if exports[0].Status == nil {
		t.Fatal("the held export must carry a status document")
	}
	if status := exports[0].Status; status.ExportID != 9 || status.OwnerID != "o1" ||
		status.Epoch != 7 || status.UsedBytes != 1024 {
		t.Errorf("status = %+v, want export 9 owned by o1 at epoch 7 with 1024 bytes used", status)
	}
	if exports[1].Status != nil || !exports[1].NotHeld {
		t.Errorf("unheld export = %+v, want a NotHeld entry with no status document", exports[1])
	}
	if len(got.UnreachableNodes) != 1 || got.UnreachableNodes[0].Node != "10.0.0.3:9000" ||
		got.UnreachableNodes[0].Detail != "context deadline exceeded" {
		t.Errorf("unreachableNodes = %+v, want one entry for 10.0.0.3:9000 with its detail", got.UnreachableNodes)
	}
}

// TestFilesExportsQueryRejectsIDCountsLocally verifies that an id list the
// server would refuse never reaches it, so a caller holding too many ids fails
// on the call rather than on a round trip.
func TestFilesExportsQueryRejectsIDCountsLocally(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := newFilesExportsTestClient(t, server.URL)

	overTheCap := make([]uint64, MaxFilesExportIDsPerQuery+1)
	for idx := range overTheCap {
		overTheCap[idx] = uint64(idx)
	}

	for _, tc := range []struct {
		name      string
		exportIDs []uint64
	}{
		{name: "no_ids", exportIDs: nil},
		{name: "empty_slice", exportIDs: []uint64{}},
		{name: "over_the_cap", exportIDs: overTheCap},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := client.FilesExportsQuery(context.Background(), tc.exportIDs); err == nil {
				t.Fatal("FilesExportsQuery should reject this id list")
			}
		})
	}

	if requests != 0 {
		t.Errorf("the server received %d requests, want 0", requests)
	}
}

// TestFilesNodeExportsRequest verifies that the listing sends no query at
// all, and that each node's listing decodes. A node with no daemon carries no
// listing, and a listing without a time carries no TS.
func TestFilesNodeExportsRequest(t *testing.T) {
	const reply = `{
		"results": [
			{
				"node": "10.0.0.1:9000",
				"reach": "serving",
				"daemon": {"exports": [1, 4], "bootId": "3f9c", "ts": "2026-10-03T10:00:00Z"}
			},
			{"node": "10.0.0.2:9000", "reach": "no-daemon", "detail": "no daemon"},
			{"node": "10.0.0.3:9000", "reach": "serving", "daemon": {"exports": []}},
			{"node": "10.0.0.4:9000", "reach": "serving", "daemon": {"exports": [1, 4], "truncated": true}}
		],
		"count": 4,
		"total": 4
	}`

	server, seen := newFilesJSONServer(t, http.StatusOK, reply)

	got, err := newFilesExportsTestClient(t, server.URL).FilesNodeExports(context.Background())
	if err != nil {
		t.Fatalf("FilesNodeExports: %v", err)
	}

	if len(*seen) != 1 {
		t.Fatalf("the server saw %d requests, want 1", len(*seen))
	}
	if req := (*seen)[0]; req.method != http.MethodGet || req.path != "/minio/admin/files/v1/nodes/exports" || len(req.query) != 0 {
		t.Errorf("request = %s %s %v, want GET on the node exports path with no query", req.method, req.path, req.query)
	}

	if len(got.Results) != 4 {
		t.Fatalf("results = %d, want 4", len(got.Results))
	}
	daemon := got.Results[0].Daemon
	if daemon == nil || !slices.Equal(daemon.Exports, []uint64{1, 4}) || daemon.BootID != "3f9c" ||
		daemon.TS == nil || !daemon.TS.Equal(time.Date(2026, 10, 3, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("daemon = %+v, want exports [1 4] under boot id 3f9c at 10:00 UTC", daemon)
	}
	if got.Results[1].Daemon != nil {
		t.Errorf("a node with no daemon carried a listing: %+v", got.Results[1].Daemon)
	}
	// A node serving nothing still answered, which is what separates it from
	// a node with no daemon.
	if empty := got.Results[2].Daemon; empty == nil || len(empty.Exports) != 0 || empty.TS != nil {
		t.Errorf("empty listing = %+v, want a listing with no exports and no time", empty)
	}
	if cut := got.Results[3].Daemon; cut == nil || !cut.Truncated {
		t.Errorf("truncated listing = %+v, want Truncated", cut)
	}
}

// TestFilesExportsQueryAtTheCap verifies the boundary is inclusive: exactly
// MaxFilesExportIDsPerQuery ids is a request the client sends.
func TestFilesExportsQueryAtTheCap(t *testing.T) {
	var ids string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ids = r.URL.Query().Get("exportID")
		w.WriteHeader(http.StatusOK)
		if err := json.NewEncoder(w).Encode(&FilesExportsQueryResponse{}); err != nil {
			t.Errorf("encode reply: %v", err)
		}
	}))
	defer server.Close()

	atTheCap := make([]uint64, MaxFilesExportIDsPerQuery)
	for idx := range atTheCap {
		atTheCap[idx] = uint64(idx)
	}

	if _, err := newFilesExportsTestClient(t, server.URL).FilesExportsQuery(context.Background(), atTheCap); err != nil {
		t.Fatalf("FilesExportsQuery: %v", err)
	}
	if got := len(strings.Split(ids, ",")); got != MaxFilesExportIDsPerQuery {
		t.Errorf("the server saw %d ids, want %d", got, MaxFilesExportIDsPerQuery)
	}
}

// TestFilesExportsQueryLeaseTimes verifies what a nil LastRenew means on the
// wire: a daemon that has never renewed a lease is distinguishable from one
// that renewed at an unknown time, without a sentinel age.
func TestFilesExportsQueryLeaseTimes(t *testing.T) {
	renewed := time.Date(2026, 9, 16, 10, 30, 0, 0, time.UTC)
	taken := time.Date(2026, 9, 16, 10, 30, 5, 0, time.UTC)

	want := FilesExportsQueryResponse{
		Results: []FilesNodeStatus{{
			Node:  "10.0.0.1:9000",
			Reach: FilesNodeServing,
			Exports: []FilesExportResult{
				{ExportID: 1, Status: &FilesExportStatus{
					ExportID: 1, Leasing: true, Held: true,
					LastRenew: &renewed, TTLSecs: 30, TS: taken,
				}},
				{ExportID: 2, Status: &FilesExportStatus{
					ExportID: 2, Leasing: true, TS: taken,
				}},
			},
		}},
		Count: 1,
		Total: 1,
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		if err := json.NewEncoder(w).Encode(&want); err != nil {
			t.Errorf("encode reply: %v", err)
		}
	}))
	defer server.Close()

	got, err := newFilesExportsTestClient(t, server.URL).FilesExportsQuery(context.Background(), []uint64{1, 2})
	if err != nil {
		t.Fatalf("FilesExportsQuery: %v", err)
	}
	if len(got.Results) != 1 || len(got.Results[0].Exports) != 2 {
		t.Fatalf("results = %+v, want one node holding two exports", got.Results)
	}
	exports := got.Results[0].Exports

	renewedStatus := exports[0].Status
	if renewedStatus == nil || renewedStatus.LastRenew == nil {
		t.Fatalf("export 1 = %+v, want a status document carrying a renewal time", exports[0])
	}
	if !renewedStatus.LastRenew.Equal(renewed) {
		t.Errorf("lastRenew = %s, want %s", renewedStatus.LastRenew, renewed)
	}
	if !renewedStatus.TS.Equal(taken) {
		t.Errorf("ts = %s, want %s", renewedStatus.TS, taken)
	}

	neverRenewed := exports[1].Status
	if neverRenewed == nil {
		t.Fatal("export 2 must carry a status document")
	}
	if neverRenewed.LastRenew != nil {
		t.Errorf("lastRenew = %s, want nil for a lease that was never renewed", neverRenewed.LastRenew)
	}
	if !neverRenewed.Leasing {
		t.Error("leasing must survive the round trip, so a never-renewed lease is not read as an unleased export")
	}
}

// filesWireKey matches a camelCase JSON key in which every capital starts a
// word or belongs to the initialism ID, so "exportID" passes and "ExportID"
// and "export_id" do not.
var filesWireKey = regexp.MustCompile(`^[a-z][a-z0-9]*([A-Z][a-z0-9]+|ID)*$`)

// TestFilesWireKeys verifies that every JSON key of the Files admin API types
// is camelCase, and that each cluster-wide reply names the nodes it missed in
// unreachableNodes. The server is expected to encode these types, so their keys
// are the API's wire format.
func TestFilesWireKeys(t *testing.T) {
	unreachableType := reflect.TypeOf(FilesUnreachableNode{})
	seen := make(map[reflect.Type]bool)

	var walk func(typ reflect.Type)
	walk = func(typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || typ == reflect.TypeOf(time.Time{}) || seen[typ] {
			return
		}
		// A type of another package, such as filesaccess.Rule, owns its wire
		// form, and its own tests check it.
		if typ.PkgPath() != reflect.TypeFor[FilesExport]().PkgPath() {
			return
		}
		seen[typ] = true
		for idx := range typ.NumField() {
			field := typ.Field(idx)
			if !field.IsExported() {
				continue
			}
			key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if key == "-" {
				continue
			}
			if key == "" {
				key = field.Name
			}
			if !filesWireKey.MatchString(key) {
				t.Errorf("%s.%s is encoded as %q, which is not camelCase", typ.Name(), field.Name, key)
			}
			if field.Type.Kind() == reflect.Slice && field.Type.Elem() == unreachableType && key != "unreachableNodes" {
				t.Errorf("%s.%s names missed nodes as %q, want unreachableNodes", typ.Name(), field.Name, key)
			}
			walk(field.Type)
		}
	}
	for _, root := range []any{
		FilesExportsQueryResponse{},
		FilesCellsResponse{},
		FilesClientsResponse{},
		FilesEvictResult{},
		FilesAuthResponse{},
		FilesAuthSetRequest{},
		FilesExportList{},
		FilesExport{},
		FilesStatsList{},
		FilesExportSpec{},
		FilesQuotaChange{},
		FilesAccessChange{},
		FilesRemoveResult{},
		filesQuotaBody{},
		filesAccessBody{},
	} {
		walk(reflect.TypeOf(root))
	}
}

// filesRequest is what a test server saw of one request.
type filesRequest struct {
	method      string
	path        string
	rawPath     string
	query       url.Values
	contentType string
	ifMatch     string
	body        []byte
}

// newFilesJSONServer answers every request with status and body, and records
// each request it saw.
func newFilesJSONServer(t *testing.T, status int, body string) (*httptest.Server, *[]filesRequest) {
	t.Helper()
	var seen []filesRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		seen = append(seen, filesRequest{r.Method, r.URL.Path, r.URL.EscapedPath(), r.URL.Query(), r.Header.Get("Content-Type"), r.Header.Get("If-Match"), sent})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("write reply: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	return server, &seen
}

// TestListFilesExportsRequest verifies the path and filters ListFilesExports
// sends, and that it decodes the sample reply of MANAGEMENT-API.md §2: an
// export on a node that did not answer is still listed, with no usage.
func TestListFilesExportsRequest(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, `{
  "exports": [
    {"name": "carol", "exportID": 104, "pseudo": "/home/carol", "node": "node03.example.com",
     "status": "serving", "usedBytes": 1288490188, "quotaBytes": 21474836480},
    {"name": "frank", "exportID": 107, "pseudo": "/home/frank", "node": "node02.example.com",
     "status": "unreachable", "quotaBytes": 10737418240},
    {"name": "gina", "exportID": 108, "generation": "5e9d31", "pseudo": "/home/gina", "node": "node03.example.com",
     "status": "removing", "applied": false, "quotaBytes": 0}
  ],
  "unreachableNodes": [
    {"node": "node02.example.com", "detail": "files: no AIStor Files daemon on this node"}
  ]
}`)
	client := newFilesExportsTestClient(t, server.URL)

	got, err := client.ListFilesExports(context.Background(), FilesListOptions{Node: "node03", Status: FilesExportServing})
	if err != nil {
		t.Fatalf("ListFilesExports: %v", err)
	}
	req := (*seen)[0]
	if req.method != http.MethodGet {
		t.Errorf("method = %s, want GET", req.method)
	}
	if want := "/minio/admin/files/v1/exports"; req.path != want {
		t.Errorf("path = %s, want %s", req.path, want)
	}
	if n, s := req.query.Get("node"), req.query.Get("status"); n != "node03" || s != "serving" {
		t.Errorf("node/status = %q/%q, want node03/serving", n, s)
	}

	if len(got.Exports) != 3 {
		t.Fatalf("exports = %+v, want 3", got.Exports)
	}
	if gina := got.Exports[2]; gina.Status != FilesExportRemoving || gina.Generation != "5e9d31" || gina.Applied == nil || *gina.Applied {
		t.Errorf("gina = %+v, want a removing export at generation 5e9d31 not yet applied", gina)
	}
	carol, frank := got.Exports[0], got.Exports[1]
	if carol.Name != "carol" || carol.ExportID != 104 || carol.Status != FilesExportServing ||
		carol.QuotaBytes != 21474836480 || carol.UsedBytes == nil || *carol.UsedBytes != 1288490188 {
		t.Errorf("carol = %+v", carol)
	}
	if frank.Status != FilesExportUnreachable || frank.UsedBytes != nil {
		t.Errorf("frank = %+v, want unreachable with no usage", frank)
	}
	if len(got.UnreachableNodes) != 1 || got.UnreachableNodes[0].Node != "node02.example.com" ||
		got.UnreachableNodes[0].Detail == "" {
		t.Errorf("unreachableNodes = %+v", got.UnreachableNodes)
	}

	// No option narrows nothing, so no filter is sent.
	if _, err := client.ListFilesExports(context.Background(), FilesListOptions{}); err != nil {
		t.Fatalf("ListFilesExports: %v", err)
	}
	if q := (*seen)[1].query; len(q) != 0 {
		t.Errorf("query = %v, want none", q)
	}
}

// TestGetFilesExportRequest verifies that a name and an id are both sent as
// given, and that the sample reply of MANAGEMENT-API.md §3 decodes with its
// access rules in evaluation order.
func TestGetFilesExportRequest(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, `{
  "name": "carol", "exportID": 104, "generation": "5f2c44", "pseudo": "/home/carol", "node": "node03.example.com",
  "accessType": "rw", "squash": "root", "quotaBytes": 21474836480,
  "rootDirUid": 1001, "rootDirGid": 1001, "rootDirMode": 493, "anonUid": 65534, "anonGid": 65534,
  "accessRules": [
    {"clients": ["10.20.9.0/24"], "accessType": "none"},
    {"clients": ["10.20.4.7", "10.20.4.8"], "accessType": "rw"},
    {"clients": ["*.corp.example.com", "10.20.0.0/16"], "accessType": "ro"}
  ],
  "status": "serving", "applied": true, "usedBytes": 1288490188
}`)
	client := newFilesExportsTestClient(t, server.URL)

	for _, tc := range []struct{ export, rawPath string }{
		{"carol", "/minio/admin/files/v1/exports/carol"},
		{"104", "/minio/admin/files/v1/exports/104"},
		{"a b?", "/minio/admin/files/v1/exports/a%20b%3F"},
		// An unescaped / would route to another path.
		{"a/b", "/minio/admin/files/v1/exports/a%2Fb"},
	} {
		got, err := client.GetFilesExport(context.Background(), tc.export)
		if err != nil {
			t.Fatalf("GetFilesExport(%q): %v", tc.export, err)
		}
		req := (*seen)[len(*seen)-1]
		if req.method != http.MethodGet || req.rawPath != tc.rawPath || len(req.query) != 0 {
			t.Errorf("GetFilesExport(%q) sent %s %s?%v, want GET %s", tc.export, req.method, req.rawPath, req.query, tc.rawPath)
		}

		want := FilesExport{
			Name: "carol", ExportID: 104, Generation: "5f2c44", Pseudo: "/home/carol", Node: "node03.example.com",
			Status: FilesExportServing, Applied: filesBool(true), AccessType: FilesAccessRW, Squash: FilesSquashRoot, QuotaBytes: 21474836480,
			RootDirUID: new(uint32(1001)), RootDirGID: new(uint32(1001)), RootDirMode: new(uint32(0o755)),
			AnonUID: new(uint32(65534)), AnonGID: new(uint32(65534)),
			AccessRules: mustFilesRules("10.20.9.0/24 none\n" +
				"10.20.4.7,10.20.4.8 rw\n" +
				"*.corp.example.com,10.20.0.0/16 ro\n").All(),
		}
		used := got.UsedBytes
		got.UsedBytes = nil
		if !reflect.DeepEqual(got, want) {
			t.Errorf("GetFilesExport(%q) = %+v, want %+v", tc.export, got, want)
		}
		if used == nil || *used != 1288490188 {
			t.Errorf("usedBytes = %v, want 1288490188", used)
		}
	}
}

// TestGetFilesExportRefusesLocally verifies that a token naming no export
// never reaches the server. "stats" would reach the fleet stats endpoint and
// decode into an empty export rather than fail.
func TestGetFilesExportRefusesLocally(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, `{}`)
	client := newFilesExportsTestClient(t, server.URL)

	for _, export := range []string{"", "stats"} {
		if _, err := client.GetFilesExport(context.Background(), export); err == nil {
			t.Errorf("GetFilesExport(%q) should fail", export)
		}
	}
	if len(*seen) != 0 {
		t.Errorf("the server received %d requests, want 0", len(*seen))
	}
}

// TestFilesExportStatsRequest verifies both stats endpoints, and that the
// sample reply of MANAGEMENT-API.md §6 decodes.
func TestFilesExportStatsRequest(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, `{
  "stats": [
    {"name": "carol", "exportID": 104, "node": "node03.example.com", "status": "serving",
     "usedBytes": 1288490188, "limitBytes": 21474836480},
    {"name": "frank", "exportID": 107, "node": "node02.example.com", "status": "unreachable",
     "limitBytes": 10737418240}
  ],
  "unreachableNodes": [{"node": "node02.example.com", "detail": "down"}]
}`)
	client := newFilesExportsTestClient(t, server.URL)

	got, err := client.FilesExportStats(context.Background(), "", FilesStatsOptions{Node: "node03"})
	if err != nil {
		t.Fatalf("FilesExportStats: %v", err)
	}
	req := (*seen)[0]
	if want := "/minio/admin/files/v1/exports/stats"; req.method != http.MethodGet || req.path != want {
		t.Errorf("fleet stats sent %s %s, want GET %s", req.method, req.path, want)
	}
	if n := req.query.Get("node"); n != "node03" {
		t.Errorf("node = %q, want node03", n)
	}
	if len(got.Stats) != 2 || got.Stats[0].UsedBytes == nil || *got.Stats[0].UsedBytes != 1288490188 ||
		got.Stats[0].LimitBytes != 21474836480 || got.Stats[1].UsedBytes != nil ||
		got.Stats[1].Status != FilesExportUnreachable || len(got.UnreachableNodes) != 1 {
		t.Errorf("stats = %+v", got)
	}

	if _, err := client.FilesExportStats(context.Background(), "104", FilesStatsOptions{}); err != nil {
		t.Fatalf("FilesExportStats: %v", err)
	}
	req = (*seen)[1]
	if want := "/minio/admin/files/v1/exports/104/stats"; req.path != want || len(req.query) != 0 {
		t.Errorf("per-export stats sent %s?%v, want %s", req.path, req.query, want)
	}

	// The per-export form is neither narrowed nor paged, so each option is
	// refused before a request is sent.
	for _, opts := range []FilesStatsOptions{{Node: "node03"}, {Limit: 10}, {ContinuationToken: "t"}} {
		if _, err := client.FilesExportStats(context.Background(), "104", opts); err == nil {
			t.Errorf("FilesExportStats with an export and %+v succeeded, want an error", opts)
		}
	}
	if len(*seen) != 2 {
		t.Errorf("the server received %d requests, want 2", len(*seen))
	}
}

// TestFilesListsEncodeEmptyAsArray verifies that a server listing nothing
// replies with [], as the samples of MANAGEMENT-API.md show, rather than null.
func TestFilesListsEncodeEmptyAsArray(t *testing.T) {
	for _, tc := range []struct {
		v   any
		key string
	}{
		{FilesExportList{}, `"exports":[]`},
		{&FilesExportList{}, `"exports":[]`},
		{FilesStatsList{}, `"stats":[]`},
		{&FilesStatsList{}, `"stats":[]`},
		{FilesDaemonExports{}, `"exports":[]`},
		{&FilesNodeStatus{Daemon: &FilesDaemonExports{}}, `"exports":[]`},
		{FilesCellsResponse{}, `"cells":[]`},
		{&FilesCellsResponse{}, `"cells":[]`},
		{FilesClientsResponse{}, `"nodes":{}`},
		{&FilesClientsResponse{}, `"nodes":{}`},
	} {
		body, err := json.Marshal(tc.v)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), tc.key) {
			t.Errorf("%T encodes as %s, want %s", tc.v, body, tc.key)
		}
	}
}

// TestFilesReadErrorCode verifies that the Files error envelope reaches the
// caller as an ErrorResponse carrying its code, so a caller switches on the
// code rather than the message.
func TestFilesReadErrorCode(t *testing.T) {
	server, _ := newFilesJSONServer(t, http.StatusNotFound,
		`{"code": "ExportNotFound", "message": "no export named carol", "requestId": "18B3D491BB8DCD15"}`)
	client := newFilesExportsTestClient(t, server.URL)

	for name, call := range map[string]func() error{
		"list": func() error { _, err := client.ListFilesExports(context.Background(), FilesListOptions{}); return err },
		"get":  func() error { _, err := client.GetFilesExport(context.Background(), "carol"); return err },
		"stats": func() error {
			_, err := client.FilesExportStats(context.Background(), "carol", FilesStatsOptions{})
			return err
		},
		"query": func() error {
			_, err := client.FilesExportsQuery(context.Background(), []uint64{4})
			return err
		},
		"node listing": func() error { _, err := client.FilesNodeExports(context.Background()); return err },
	} {
		err := call()
		var errResp ErrorResponse
		if !errors.As(err, &errResp) {
			t.Fatalf("%s: err = %v (%T), want an ErrorResponse", name, err, err)
		}
		if errResp.Code != FilesErrExportNotFound || errResp.RequestID != "18B3D491BB8DCD15" {
			t.Errorf("%s: error = %+v, want code %s", name, errResp, FilesErrExportNotFound)
		}
	}
}

// TestFilesReservedExportNames verifies that a name that would reach a route
// other than the export's is refused before a request is sent, by both methods
// that take an export.
func TestFilesReservedExportNames(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, `{}`)
	client := newFilesExportsTestClient(t, server.URL)

	for _, name := range []string{"stats", ".", ".."} {
		if _, err := client.GetFilesExport(context.Background(), name); err == nil {
			t.Errorf("GetFilesExport(%q) succeeded, want an error", name)
		}
		if _, err := client.FilesExportStats(context.Background(), name, FilesStatsOptions{}); err == nil {
			t.Errorf("FilesExportStats(%q) succeeded, want an error", name)
		}
	}
	if len(*seen) != 0 {
		t.Errorf("the server received %d requests, want 0", len(*seen))
	}
}

// TestFilesRead426IsNotRetried verifies that a 426 on a Files path, which has
// no admin API version to downgrade, is returned after one request. A server
// with no Files routes answers so. An export name holding the admin API
// version, such as v4home, is not rewritten either.
func TestFilesRead426IsNotRetried(t *testing.T) {
	for _, name := range []string{"carol", "v4home"} {
		server, seen := newFilesJSONServer(t, http.StatusUpgradeRequired,
			`{"Code": "XMinioAdminVersionMismatch", "Message": "upgrade"}`)

		_, err := newFilesExportsTestClient(t, server.URL).GetFilesExport(context.Background(), name)
		if ToErrorResponse(err).Code != "XMinioAdminVersionMismatch" {
			t.Errorf("%s: err = %v, want XMinioAdminVersionMismatch", name, err)
		}
		if len(*seen) != 1 {
			t.Errorf("%s: the server received %d requests, want 1", name, len(*seen))
		}
		if want := "/minio/admin/files/v1/exports/" + name; (*seen)[0].path != want {
			t.Errorf("%s: path = %s, want %s", name, (*seen)[0].path, want)
		}
	}
}

// closeTracker is a RoundTripper that records whether each response body it
// returns was closed, and whether the earlier ones were closed by the time the
// next request was sent.
type closeTracker struct {
	next   http.RoundTripper
	bodies []*trackedBody
	// openAtRetry is set when a request is sent while an earlier response
	// body is still open.
	openAtRetry bool
}

type trackedBody struct {
	io.ReadCloser
	closed bool
}

func (b *trackedBody) Close() error {
	b.closed = true
	return b.ReadCloser.Close()
}

func (c *closeTracker) RoundTrip(r *http.Request) (*http.Response, error) {
	for _, body := range c.bodies {
		if !body.closed {
			c.openAtRetry = true
		}
	}
	resp, err := c.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	body := &trackedBody{ReadCloser: resp.Body}
	c.bodies = append(c.bodies, body)
	resp.Body = body
	return resp, nil
}

// TestAdmin426RetriesOnOldPrefix verifies that a 426 on an admin API path is
// retried once on the old version, that only the leading version is rewritten,
// not one later in the path, and that the 426 response is closed before the
// retry so its connection is not leaked. The prefixes are pinned, because
// MADMIN_API_VERSION=v3 leaves no older version to retry on.
func TestAdmin426RetriesOnOldPrefix(t *testing.T) {
	setAdminAPIPrefixes(t, "/v4", "/v3")
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path)
		if strings.HasPrefix(r.URL.Path, "/minio/admin"+adminAPIPrefix) {
			w.WriteHeader(http.StatusUpgradeRequired)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	client := newFilesExportsTestClient(t, server.URL)
	tracker := &closeTracker{next: client.httpClient.Transport}
	client.httpClient.Transport = tracker

	resp, err := client.executeMethod(context.Background(),
		http.MethodGet, requestData{relPath: adminAPIPrefix + "/probe" + adminAPIPrefix})
	if err != nil {
		t.Fatalf("executeMethod: %v", err)
	}
	want := []string{
		"/minio/admin" + adminAPIPrefix + "/probe" + adminAPIPrefix,
		"/minio/admin" + adminAPIOldPrefix + "/probe" + adminAPIPrefix,
	}
	if !slices.Equal(seen, want) {
		t.Errorf("paths = %v, want %v", seen, want)
	}
	if len(tracker.bodies) != 2 {
		t.Fatalf("the transport returned %d responses, want 2", len(tracker.bodies))
	}
	if tracker.openAtRetry {
		t.Error("the 426 response was not closed before the retry")
	}
	closeResponse(resp)
}

// TestFilesExportUsedBytesOnTheWire verifies what the server encodes: usage
// that is unknown is absent, and a usage of zero is present, so neither is
// read as the other.
func TestFilesExportUsedBytesOnTheWire(t *testing.T) {
	zero := uint64(0)
	for _, tc := range []struct {
		used    *uint64
		present bool
	}{{nil, false}, {&zero, true}} {
		body, err := json.Marshal(FilesExport{Name: "carol", UsedBytes: tc.used})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(body), `"usedBytes"`); got != tc.present {
			t.Errorf("%s: usedBytes present = %v, want %v", body, got, tc.present)
		}
	}
}

// newFilesPagedServer serves pages of a fleet read at path, one per
// continuation token: pages[0] answers a request without one, and pages[i]
// the token "p<i>". Each page but the last carries the token of the next. It
// records the query of each request.
func newFilesPagedServer(t *testing.T, path, key string, pages [][]string) (*httptest.Server, *[]url.Values) {
	t.Helper()
	var seen []url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.Error(w, `{"code": "NotFound"}`, http.StatusNotFound)
			return
		}
		seen = append(seen, r.URL.Query())
		idx := 0
		if token := r.URL.Query().Get("continuation-token"); token != "" {
			if _, err := fmt.Sscanf(token, "p%d", &idx); err != nil || idx < 1 || idx >= len(pages) {
				http.Error(w, `{"code": "InvalidRequest"}`, http.StatusBadRequest)
				return
			}
		}
		entries := make([]string, len(pages[idx]))
		for i, name := range pages[idx] {
			entries[i] = fmt.Sprintf(`{"name": %q}`, name)
		}
		body := fmt.Sprintf(`{%q: [%s]`, key, strings.Join(entries, ","))
		if idx+1 < len(pages) {
			body += fmt.Sprintf(`, "nextContinuationToken": "p%d"`, idx+1)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, body+"}")
	}))
	t.Cleanup(server.Close)
	return server, &seen
}

// TestListFilesExportsPages verifies that the limit and the token are sent,
// that a limit of zero or less is left to the server, and that a caller
// following NextContinuationToken reads every page, including an empty one a
// status filter leaves, and stops only when it is empty.
func TestListFilesExportsPages(t *testing.T) {
	server, seen := newFilesPagedServer(t, "/minio/admin/files/v1/exports", "exports",
		[][]string{{"carol", "dave"}, {}, {"gina"}})
	client := newFilesExportsTestClient(t, server.URL)

	var names []string
	opts := FilesListOptions{Status: FilesExportServing, Limit: 2}
	for {
		page, err := client.ListFilesExports(context.Background(), opts)
		if err != nil {
			t.Fatalf("ListFilesExports(%+v): %v", opts, err)
		}
		for _, e := range page.Exports {
			names = append(names, e.Name)
		}
		if page.NextContinuationToken == "" {
			break
		}
		opts.ContinuationToken = page.NextContinuationToken
	}
	if !slices.Equal(names, []string{"carol", "dave", "gina"}) || len(*seen) != 3 {
		t.Fatalf("%d pages listed %v, want 3 pages of carol, dave, gina", len(*seen), names)
	}
	for idx, q := range *seen {
		want := url.Values{"status": {"serving"}, "limit": {"2"}}
		if idx > 0 {
			want.Set("continuation-token", fmt.Sprintf("p%d", idx))
		}
		if !reflect.DeepEqual(q, want) {
			t.Errorf("page %d sent %v, want %v", idx+1, q, want)
		}
	}

	for _, limit := range []int{0, -5} {
		if _, err := client.ListFilesExports(context.Background(), FilesListOptions{Limit: limit}); err != nil {
			t.Fatalf("ListFilesExports(limit %d): %v", limit, err)
		}
		if q := (*seen)[len(*seen)-1]; q.Has("limit") {
			t.Errorf("limit %d sent %v, want it left to the server", limit, q)
		}
	}
}

// TestFilesExportStatsPages verifies that the fleet stats page as the list
// does.
func TestFilesExportStatsPages(t *testing.T) {
	server, seen := newFilesPagedServer(t, "/minio/admin/files/v1/exports/stats", "stats",
		[][]string{{"carol"}, {"frank"}})
	client := newFilesExportsTestClient(t, server.URL)

	first, err := client.FilesExportStats(context.Background(), "", FilesStatsOptions{Node: "node03", Limit: 1})
	if err != nil {
		t.Fatalf("FilesExportStats: %v", err)
	}
	if len(first.Stats) != 1 || first.Stats[0].Name != "carol" || first.NextContinuationToken != "p1" {
		t.Fatalf("page 1 = %+v, want carol and a token", first)
	}
	last, err := client.FilesExportStats(context.Background(), "",
		FilesStatsOptions{Node: "node03", Limit: 1, ContinuationToken: first.NextContinuationToken})
	if err != nil {
		t.Fatalf("FilesExportStats: %v", err)
	}
	if len(last.Stats) != 1 || last.Stats[0].Name != "frank" || last.NextContinuationToken != "" {
		t.Fatalf("page 2 = %+v, want frank and no token", last)
	}
	want := url.Values{"node": {"node03"}, "limit": {"1"}, "continuation-token": {"p1"}}
	if q := (*seen)[1]; !reflect.DeepEqual(q, want) {
		t.Errorf("page 2 sent %v, want %v", q, want)
	}
}

// jsonKeys returns the top-level keys of a JSON object.
func jsonKeys(t *testing.T, body []byte) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("decode body %q: %v", body, err)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// TestAddFilesExportRequest verifies that AddFilesExport sends a PUT carrying
// only the fields MANAGEMENT-API.md §1 lists, since the server refuses an
// unknown one, and leaves a default out rather than sending a zero. It decodes
// the 202 sample reply.
func TestAddFilesExportRequest(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusAccepted, `{
  "name": "carol", "exportID": 104, "generation": "5f2a91", "pseudo": "/home/carol", "node": "node03.example.com",
  "status": "pending", "accessType": "rw", "squash": "root", "quotaBytes": 10737418240,
  "rootDirUid": 1001, "rootDirGid": 3000, "rootDirMode": 1533, "anonUid": 2000, "anonGid": 2001
}`)
	client := newFilesExportsTestClient(t, server.URL)

	id := uint64(104)
	rootUID, rootGID, rootMode, anonUID, anonGID := uint32(1001), uint32(3000), uint32(0o2775), uint32(2000), uint32(2001)
	got, err := client.AddFilesExport(context.Background(), FilesExportSpec{
		Name: "carol", Pseudo: "/home/carol", AccessType: FilesAccessRW, Squash: FilesSquashRoot,
		QuotaBytes: 10737418240, Node: "node03.example.com", ExportID: &id,
		RootDirUID: &rootUID, RootDirGID: &rootGID, RootDirMode: &rootMode, AnonUID: &anonUID, AnonGID: &anonGID,
	})
	if err != nil {
		t.Fatalf("AddFilesExport: %v", err)
	}
	req := (*seen)[0]
	if want := "/minio/admin/files/v1/exports"; req.method != http.MethodPut || req.path != want {
		t.Errorf("sent %s %s, want PUT %s", req.method, req.path, want)
	}
	if req.contentType != "application/json" {
		t.Errorf("content type = %q, want application/json", req.contentType)
	}
	if keys, want := jsonKeys(t, req.body), []string{
		"accessType", "anonGid", "anonUid", "exportID", "name", "node", "pseudo", "quotaBytes",
		"rootDirGid", "rootDirMode", "rootDirUid", "squash",
	}; !slices.Equal(keys, want) {
		t.Errorf("body keys = %v, want %v", keys, want)
	}
	want := FilesExport{
		Name: "carol", ExportID: 104, Generation: "5f2a91", Pseudo: "/home/carol", Node: "node03.example.com", Status: FilesExportPending,
		AccessType: FilesAccessRW, Squash: FilesSquashRoot, QuotaBytes: 10737418240,
		RootDirUID: &rootUID, RootDirGID: &rootGID, RootDirMode: &rootMode, AnonUID: &anonUID, AnonGID: &anonGID,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reply = %+v, want %+v", got, want)
	}

	if _, err := client.AddFilesExport(context.Background(), FilesExportSpec{Name: "dave", Pseudo: "/home/dave"}); err != nil {
		t.Fatalf("AddFilesExport: %v", err)
	}
	if keys, want := jsonKeys(t, (*seen)[1].body), []string{"name", "pseudo"}; !slices.Equal(keys, want) {
		t.Errorf("body keys = %v, want %v: a default is left to the server", keys, want)
	}
}

// mustFilesRules parses a rules file, and panics on an error: the tests pass
// only valid ones.
func mustFilesRules(file string) filesaccess.Rules {
	rules, err := filesaccess.Parse(strings.NewReader(file), "test")
	if err != nil {
		panic(err)
	}
	return rules
}

// filesWrites calls each Files write once against client.
func filesWrites(ctx context.Context, client *AdminClient) map[string]func() error {
	rules := mustFilesRules("* rw")
	return map[string]func() error{
		"add": func() error {
			_, err := client.AddFilesExport(ctx, FilesExportSpec{Name: "carol", Pseudo: "/home/carol"})
			return err
		},
		"quota":  func() error { _, err := client.SetFilesExportQuota(ctx, "carol", "5f2a91", 1); return err },
		"access": func() error { _, err := client.SetFilesExportAccess(ctx, "carol", "5f2a91", rules); return err },
		"clear":  func() error { _, err := client.ClearFilesExportAccess(ctx, "carol", "5f2a91"); return err },
		"remove": func() error {
			_, err := client.RemoveFilesExport(ctx, "carol", "5f2a91", FilesRemoveOptions{Purge: true})
			return err
		},
	}
}

// TestFilesWriteSendsIfMatch verifies that every per-export write names its
// generation in If-Match as a quoted entity tag, and that an add, which has no
// generation yet, names none.
func TestFilesWriteSendsIfMatch(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, `{}`)
	for name, call := range filesWrites(context.Background(), newFilesExportsTestClient(t, server.URL)) {
		before := len(*seen)
		if err := call(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := `"5f2a91"`
		if name == "add" {
			want = ""
		}
		if got := (*seen)[before].ifMatch; got != want {
			t.Errorf("%s: If-Match = %q, want %q", name, got, want)
		}
	}
}

// TestFilesWriteRefusesInvalidGeneration verifies that a per-export write
// without a generation, or with one that cannot be sent as an entity tag, is
// refused before it is sent.
func TestFilesWriteRefusesInvalidGeneration(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, `{}`)
	client := newFilesExportsTestClient(t, server.URL)
	ctx := context.Background()
	rules := mustFilesRules("* rw")

	for _, gen := range []FilesGeneration{"", "a\nb", "a\r\nb", `a"b`, "a b", "a\tb", "é", "a\x7fb"} {
		for name, call := range map[string]func() error{
			"quota":  func() error { _, err := client.SetFilesExportQuota(ctx, "carol", gen, 1); return err },
			"access": func() error { _, err := client.SetFilesExportAccess(ctx, "carol", gen, rules); return err },
			"clear":  func() error { _, err := client.ClearFilesExportAccess(ctx, "carol", gen); return err },
			"remove": func() error { _, err := client.RemoveFilesExport(ctx, "carol", gen, FilesRemoveOptions{}); return err },
		} {
			if err := call(); err == nil {
				t.Errorf("%s with generation %q should fail", name, gen)
			}
		}
	}
	if len(*seen) != 0 {
		t.Errorf("the server received %d requests, want 0", len(*seen))
	}
}

// TestFilesWriteRepeatIsExactCopy verifies that a repeated per-export write is
// the same request as its first attempt: method, path, query, If-Match and
// body. The server recognizes a replay only by comparing the two.
func TestFilesWriteRepeatIsExactCopy(t *testing.T) {
	type attempt struct{ method, path, query, ifMatch, body string }
	var mu sync.Mutex
	var seen []attempt
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, attempt{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("If-Match"), string(b)})
		mu.Unlock()
		if n.Add(1)%2 == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		io.WriteString(w, `{}`)
	}))
	t.Cleanup(server.Close)

	for name, call := range filesWrites(context.Background(), newFilesExportsTestClient(t, server.URL)) {
		if name == "add" {
			continue // an add is not repeated after a 502
		}
		mu.Lock()
		seen = nil
		mu.Unlock()
		if err := call(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		mu.Lock()
		if len(seen) != 2 || seen[0] != seen[1] {
			t.Errorf("%s: the repeat differs from the first attempt: %+v", name, seen)
		}
		mu.Unlock()
	}
}

// filesScriptedReply is one answer of newFilesScriptedServer. A zero status
// drops the connection instead, so the outcome is unknown to the client.
type filesScriptedReply struct {
	status int
	body   string
}

// newFilesScriptedServer answers the n-th write, counting from 0, with
// writes[n], and every later one with the last entry. A GET is answered with
// read. It returns the server and its write and read counts.
func newFilesScriptedServer(t *testing.T, read filesScriptedReply, writes ...filesScriptedReply) (*httptest.Server, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var nWrites, nReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := read
		if r.Method == http.MethodGet {
			nReads.Add(1)
		} else {
			n := int(nWrites.Add(1)) - 1
			reply = writes[min(n, len(writes)-1)]
		}
		if reply.status == 0 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			conn.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(reply.status)
		io.WriteString(w, reply.body)
	}))
	t.Cleanup(server.Close)
	return server, &nWrites, &nReads
}

var (
	filesDropped  = filesScriptedReply{}
	filesModified = filesScriptedReply{http.StatusPreconditionFailed, `{"code": "ExportModified", "message": "changed"}`}
	filesExists   = filesScriptedReply{http.StatusConflict, `{"code": "ExportAlreadyExists", "message": "taken"}`}
	filesNotFound = filesScriptedReply{http.StatusNotFound, `{"code": "ExportNotFound", "message": "gone"}`}
	filesCarol    = filesScriptedReply{http.StatusOK, `{"name": "carol", "exportID": 104, "generation": "5f2c44",
		"pseudo": "/home/carol", "accessType": "rw", "squash": "root", "quotaBytes": 1}`}
)

// TestFilesWriteRetriesOnUnknownOutcome verifies that every per-export write
// is repeated after an answer that leaves its outcome unknown, since a repeat
// cannot apply it twice, and that an add, which a repeat could apply twice, is
// repeated only after an answer the server sends before acting.
func TestFilesWriteRetriesOnUnknownOutcome(t *testing.T) {
	for _, tc := range []struct {
		name      string
		first     filesScriptedReply
		addRepeat bool
	}{
		{"dropped_connection", filesDropped, false},
		{"bad_gateway", filesScriptedReply{http.StatusBadGateway, `bad gateway`}, false},
		{"gateway_timeout", filesScriptedReply{http.StatusGatewayTimeout, `gateway timeout`}, false},
		{"unavailable", filesScriptedReply{http.StatusServiceUnavailable, `unavailable`}, false},
		// AIStor sends both after it has acted too: write quorum failed, or a
		// deadline passed.
		{"slow_down", filesScriptedReply{http.StatusServiceUnavailable, `{"code": "SlowDown", "message": "slow down"}`}, false},
		{"request_timeout", filesScriptedReply{http.StatusServiceUnavailable, `{"code": "RequestTimeout", "message": "timed out"}`}, false},
		{"throttled", filesScriptedReply{http.StatusTooManyRequests, `too many requests`}, true},
		// The node's config lock was not free: nothing was recorded.
		{"node_busy", filesScriptedReply{http.StatusServiceUnavailable, `{"code": "NodeBusy", "message": "could not take the config lock of node03 in time"}`}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server, writes, _ := newFilesScriptedServer(t, filesCarol, tc.first, filesScriptedReply{http.StatusOK, `{}`})
			for name, call := range filesWrites(context.Background(), newFilesExportsTestClient(t, server.URL)) {
				writes.Store(0)
				err := call()
				want := int32(2)
				if name == "add" && !tc.addRepeat {
					want = 1
					if err == nil {
						t.Errorf("%s: an add whose outcome is unknown should fail", name)
					}
				} else if err != nil {
					t.Errorf("%s: %v", name, err)
				}
				if n := writes.Load(); n != want {
					t.Errorf("%s: the server received %d writes, want %d", name, n, want)
				}
			}
		})
	}
}

// TestFilesWriteNodeUnreachableIsFinal verifies that a 503 carrying
// NodeUnreachable is returned without a repeat. The change is recorded, so a
// repeat would only wait, with backoff, for the node to answer.
func TestFilesWriteNodeUnreachableIsFinal(t *testing.T) {
	nodeUnreachable := filesScriptedReply{http.StatusServiceUnavailable, `{"code": "NodeUnreachable", "message": "node03 did not answer"}`}
	server, writes, _ := newFilesScriptedServer(t, filesCarol, nodeUnreachable, filesScriptedReply{http.StatusOK, `{}`})
	for name, call := range filesWrites(context.Background(), newFilesExportsTestClient(t, server.URL)) {
		writes.Store(0)
		if err := call(); ToErrorResponse(err).Code != FilesErrNodeUnreachable {
			t.Errorf("%s: err = %v, want code %s", name, err, FilesErrNodeUnreachable)
		}
		if n := writes.Load(); n != 1 {
			t.Errorf("%s: the server received %d writes, want 1", name, n)
		}
	}
}

// TestFilesWriteNodeBusyIsRepeatedOnce verifies that a write meeting NodeBusy
// is repeated once, not MaxRetry times: each attempt already waited on the
// server for the node's lock.
func TestFilesWriteNodeBusyIsRepeatedOnce(t *testing.T) {
	nodeBusy := filesScriptedReply{http.StatusServiceUnavailable, `{"code": "NodeBusy", "message": "could not take the config lock of node03 in time"}`}
	server, writes, _ := newFilesScriptedServer(t, filesCarol, nodeBusy, nodeBusy, nodeBusy, filesScriptedReply{http.StatusOK, `{}`})
	for name, call := range filesWrites(context.Background(), newFilesExportsTestClient(t, server.URL)) {
		writes.Store(0)
		if err := call(); ToErrorResponse(err).Code != FilesErrNodeBusy {
			t.Errorf("%s: err = %v, want code %s", name, err, FilesErrNodeBusy)
		}
		if n := writes.Load(); n != 1+filesBusyRepeats {
			t.Errorf("%s: the server received %d writes, want %d", name, n, 1+filesBusyRepeats)
		}
	}
}

// TestFilesWriteSendsWithoutRetries verifies that a MaxRetry of zero still
// sends a write once, and reports the answer rather than a success nothing
// was sent for.
func TestFilesWriteSendsWithoutRetries(t *testing.T) {
	saved := MaxRetry
	MaxRetry = 0
	t.Cleanup(func() { MaxRetry = saved })

	server, writes, _ := newFilesScriptedServer(t, filesCarol, filesScriptedReply{http.StatusBadGateway, `bad gateway`})
	for name, call := range filesWrites(context.Background(), newFilesExportsTestClient(t, server.URL)) {
		writes.Store(0)
		if err := call(); err == nil {
			t.Errorf("%s: a 502 should fail", name)
		}
		if n := writes.Load(); n != 1 {
			t.Errorf("%s: the server received %d writes, want 1", name, n)
		}
	}
}

// filesDialFailure fails its first round trip as a refused dial that timed
// out, before any byte is sent, and passes every later one on.
type filesDialFailure struct {
	failed atomic.Bool
}

func (f *filesDialFailure) RoundTrip(req *http.Request) (*http.Response, error) {
	if !f.failed.Swap(true) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
	}
	return http.DefaultTransport.RoundTrip(req)
}

// TestFilesWriteDialFailureSentNothing verifies that a connection that was
// never made leaves the outcome known: the write is repeated, an add
// included, and a 404 after it is the error it says, not an earlier remove.
func TestFilesWriteDialFailureSentNothing(t *testing.T) {
	server, writes, _ := newFilesScriptedServer(t, filesCarol, filesNotFound)
	client := newFilesExportsTestClient(t, server.URL)
	client.httpClient.Transport = &filesDialFailure{}
	got, err := client.RemoveFilesExport(context.Background(), "carol", "5f2a91", FilesRemoveOptions{})
	if ToErrorResponse(err).Code != FilesErrExportNotFound || got.AlreadyRemoved {
		t.Errorf("reply = %+v, err = %v, want %s", got, err, FilesErrExportNotFound)
	}
	if n := writes.Load(); n != 1 {
		t.Errorf("the server received %d writes, want 1", n)
	}

	server, writes, _ = newFilesScriptedServer(t, filesCarol, filesScriptedReply{http.StatusAccepted, `{"name": "carol"}`})
	client = newFilesExportsTestClient(t, server.URL)
	client.httpClient.Transport = &filesDialFailure{}
	if _, err := client.AddFilesExport(context.Background(), FilesExportSpec{Name: "carol", Pseudo: "/home/carol"}); err != nil {
		t.Errorf("AddFilesExport: %v", err)
	}
	if n := writes.Load(); n != 1 {
		t.Errorf("the server received %d adds, want 1", n)
	}
}

// filesFailFirstAccept closes the first connection it accepts, so the TLS
// handshake on it fails before any byte of a request is sent.
type filesFailFirstAccept struct {
	net.Listener
	failed atomic.Bool
}

func (l *filesFailFirstAccept) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil || l.failed.Swap(true) {
			return conn, err
		}
		conn.Close()
	}
}

// newFilesHandshakeFailureServer starts a TLS server whose first handshake
// fails and which answers every write after it with reply. It returns a client
// that trusts the server, and the count of writes the server received.
func newFilesHandshakeFailureServer(t *testing.T, reply filesScriptedReply) (*AdminClient, *atomic.Int32) {
	t.Helper()
	var writes atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writes.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(reply.status)
		io.WriteString(w, reply.body)
	}))
	server.Listener = &filesFailFirstAccept{Listener: server.Listener}
	server.StartTLS()
	t.Cleanup(server.Close)

	client, err := New(mustParseHost(t, server.URL), "ak", "sk", true)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client.httpClient.Transport = server.Client().Transport
	return client, &writes
}

// TestFilesWriteHandshakeFailureSentNothing verifies that a TLS handshake
// that fails leaves the outcome known, as a failed dial does: the write is
// repeated, an add included, and a 404 after it is the error it says, not an
// earlier remove.
func TestFilesWriteHandshakeFailureSentNothing(t *testing.T) {
	client, writes := newFilesHandshakeFailureServer(t, filesNotFound)
	got, err := client.RemoveFilesExport(context.Background(), "carol", "5f2a91", FilesRemoveOptions{})
	if ToErrorResponse(err).Code != FilesErrExportNotFound || got.AlreadyRemoved {
		t.Errorf("reply = %+v, err = %v, want %s", got, err, FilesErrExportNotFound)
	}
	if n := writes.Load(); n != 1 {
		t.Errorf("the server received %d writes, want 1", n)
	}

	client, writes = newFilesHandshakeFailureServer(t, filesScriptedReply{http.StatusOK, `{"name": "carol"}`})
	if _, err := client.AddFilesExport(context.Background(), FilesExportSpec{Name: "carol", Pseudo: "/home/carol"}); err != nil {
		t.Errorf("AddFilesExport: %v", err)
	}
	if n := writes.Load(); n != 1 {
		t.Errorf("the server received %d adds, want 1", n)
	}
}

// TestFilesWriteCanceledDuringAttempt verifies that a context ending while an
// attempt waits for its answer returns that attempt's error, not the answer of
// the attempt before it.
func TestFilesWriteCanceledDuringAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writes.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `too many requests`)
			return
		}
		// The server notices the client leave only once the body is read.
		io.Copy(io.Discard, r.Body)
		cancel()
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)

	_, err := newFilesExportsTestClient(t, server.URL).SetFilesExportQuota(ctx, "carol", "5f2a91", 1)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	var errResp ErrorResponse
	if errors.As(err, &errResp) {
		t.Errorf("err = %v, want the canceled attempt's error, not the 429 before it", err)
	}
	if n := writes.Load(); n != 2 {
		t.Errorf("the server received %d writes, want 2", n)
	}
}

// filesCancelAfter reads each answer whole, then calls cancel, so the context
// ends while the client waits to repeat the request.
type filesCancelAfter struct {
	cancel context.CancelFunc
}

func (f filesCancelAfter) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	f.cancel()
	return resp, nil
}

// TestFilesWriteCanceledKeepsLastAnswer verifies that a context ending while
// a write waits to be repeated returns the server's last answer with the
// context's error, rather than the context's error alone.
func TestFilesWriteCanceledKeepsLastAnswer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server, _, _ := newFilesScriptedServer(t, filesCarol, filesScriptedReply{http.StatusBadGateway, `bad gateway`})
	client := newFilesExportsTestClient(t, server.URL)
	client.httpClient.Transport = filesCancelAfter{cancel}

	_, err := client.SetFilesExportQuota(ctx, "carol", "5f2a91", 1)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	var errResp ErrorResponse
	if !errors.As(err, &errResp) || !strings.Contains(errResp.Code, "502") {
		t.Errorf("err = %v, want the 502 answer", err)
	}
}

// TestFilesWriteFirstAnswerIsFinal verifies that a conflict on the first
// attempt means what it says: it is returned without a repeat or a read.
func TestFilesWriteFirstAnswerIsFinal(t *testing.T) {
	for _, reply := range []filesScriptedReply{filesModified, filesExists, filesNotFound} {
		server, writes, reads := newFilesScriptedServer(t, filesCarol, reply)
		for name, call := range filesWrites(context.Background(), newFilesExportsTestClient(t, server.URL)) {
			writes.Store(0)
			if err := call(); err == nil {
				t.Errorf("%s: %d answer should fail", name, reply.status)
			}
			if n := writes.Load(); n != 1 {
				t.Errorf("%s: the server received %d writes, want 1", name, n)
			}
		}
		if n := reads.Load(); n != 0 {
			t.Errorf("%d answer: the client read the export %d times, want 0", reply.status, n)
		}
	}
}

// TestFilesWriteRepeatReturnsConflict verifies that a repeat answered with a
// conflict returns it as it is, without reading the export. A 412 may follow
// its own change, but the client cannot tell it from another caller's write.
func TestFilesWriteRepeatReturnsConflict(t *testing.T) {
	for name, tc := range map[string]struct {
		answer filesScriptedReply
		code   string
	}{
		"quota":  {filesModified, FilesErrExportModified},
		"access": {filesModified, FilesErrExportModified},
		"clear":  {filesModified, FilesErrExportModified},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server, writes, reads := newFilesScriptedServer(t, filesCarol, filesDropped, tc.answer)
			call := filesWrites(context.Background(), newFilesExportsTestClient(t, server.URL))[name]
			if err := call(); ToErrorResponse(err).Code != tc.code {
				t.Errorf("err = %v, want code %s", err, tc.code)
			}
			if n := writes.Load(); n != 2 {
				t.Errorf("the server received %d writes, want 2", n)
			}
			if n := reads.Load(); n != 0 {
				t.Errorf("the client read the export %d times, want 0", n)
			}
		})
	}
}

// TestRemoveFilesExportRepeatMeetsModified verifies that a repeated remove
// answered with a 412 stays an error and is never reported as AlreadyRemoved
// when the export is still there: it may have been added again under the
// same name after the first attempt removed it, and a late request must not
// claim to have removed it.
func TestRemoveFilesExportRepeatMeetsModified(t *testing.T) {
	server, writes, reads := newFilesScriptedServer(t, filesCarol, filesDropped, filesModified)
	got, err := newFilesExportsTestClient(t, server.URL).RemoveFilesExport(context.Background(),
		"carol", "5f2a91", FilesRemoveOptions{Purge: true})
	if ToErrorResponse(err).Code != FilesErrExportModified || got.AlreadyRemoved {
		t.Errorf("reply = %+v, err = %v, want ExportModified", got, err)
	}
	if n := writes.Load(); n != 2 {
		t.Errorf("the server received %d writes, want 2", n)
	}
	// The read finds the export at another generation, so the conflict stands.
	if n := reads.Load(); n != 1 {
		t.Errorf("the client read the export %d times, want 1", n)
	}
}

// TestFilesWriteModifiedCarriesGeneration verifies that a 412 reaches the
// caller as a FilesExportModifiedError carrying the export's current
// generation, and that a caller switching on the code still finds it.
func TestFilesWriteModifiedCarriesGeneration(t *testing.T) {
	server, _ := newFilesJSONServer(t, http.StatusPreconditionFailed,
		`{"code": "ExportModified", "message": "changed", "requestId": "18B3", "generation": "5f2c44"}`)
	_, err := newFilesExportsTestClient(t, server.URL).SetFilesExportQuota(context.Background(), "carol", "5f2a91", 1)

	var modified FilesExportModifiedError
	if !errors.As(err, &modified) {
		t.Fatalf("err = %v (%T), want a FilesExportModifiedError", err, err)
	}
	if modified.Generation != "5f2c44" || modified.RequestID != "18B3" || modified.MaybeReplay {
		t.Errorf("error = %+v, want generation 5f2c44, request id 18B3 and no replay", modified)
	}
	if code := ToErrorResponse(err).Code; code != FilesErrExportModified {
		t.Errorf("code = %q, want %s", code, FilesErrExportModified)
	}
	var errResp ErrorResponse
	if !errors.As(err, &errResp) || errResp.Code != FilesErrExportModified {
		t.Errorf("errors.As found %+v, want the ErrorResponse", errResp)
	}
}

// TestFilesWriteNodeRefusedCarriesRefusal verifies that a 422 reaches the
// caller as a FilesWriteRefusedError carrying the node's reason from the
// refusal field, and none when the server sent none, that a caller switching
// on the code still finds it, and that a first attempt is not taken for a
// replay.
func TestFilesWriteNodeRefusedCarriesRefusal(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
	}{
		{"refusal_field", `{"code": "NodeRefused", "message": "node node03 refused the config", "requestId": "18B3", "refusal": "unknown host build01"}`, "unknown host build01"},
		{"message_only", `{"code": "NodeRefused", "message": "unknown host build01", "requestId": "18B3"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newFilesJSONServer(t, http.StatusUnprocessableEntity, tc.body)
			_, err := newFilesExportsTestClient(t, server.URL).SetFilesExportQuota(context.Background(), "carol", "5f2a91", 1)

			var refused FilesWriteRefusedError
			if !errors.As(err, &refused) {
				t.Fatalf("err = %v (%T), want a FilesWriteRefusedError", err, err)
			}
			if refused.Refusal != tc.want || refused.RequestID != "18B3" || refused.MaybeReplay {
				t.Errorf("error = %+v, want refusal %q, request id 18B3 and no replay", refused, tc.want)
			}
			if code := ToErrorResponse(err).Code; code != FilesErrNodeRefused {
				t.Errorf("code = %q, want %s", code, FilesErrNodeRefused)
			}
		})
	}
}

// TestFilesWriteNodeRefusedMaybeReplay verifies that a 422 after an attempt
// whose outcome was unknown is marked as a possible replay when the write
// cannot tell by reading the export: the export is named by name, or the read
// does not show the change at another generation. A read at the generation
// the write named, without the change, proves nothing was recorded.
func TestFilesWriteNodeRefusedMaybeReplay(t *testing.T) {
	nodeRefused := filesScriptedReply{http.StatusUnprocessableEntity, `{"code": "NodeRefused", "message": "unknown host build01"}`}
	other := filesReadAt(7, filesCatchAllRules, false, "unknown host build01", filesOtherAt, FilesExportServing)
	// The export read back at the generation the write named, without the
	// change: the write always moves the generation, so nothing was recorded.
	unchanged := filesScriptedReply{http.StatusOK, `{"name": "carol", "exportID": 104, "generation": "5f2a91", "changedAt": "5f2a91",
		"node": "node03", "status": "serving", "quotaBytes": 7, "accessRules": [], "applied": true}`}
	for _, tc := range []struct {
		name, export string
		read         filesScriptedReply
		reads        int32
		maybeReplay  bool
	}{
		{"by_name", "carol", other, 0, true},
		{"by_id_not_held", "104", other, 1, true},
		{"by_id_unchanged", "104", unchanged, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _, reads := newFilesScriptedServer(t, tc.read, filesDropped, nodeRefused)
			_, err := newFilesExportsTestClient(t, server.URL).SetFilesExportQuota(context.Background(), tc.export, "5f2a91", 1)

			var refused FilesWriteRefusedError
			if !errors.As(err, &refused) || refused.MaybeReplay != tc.maybeReplay || refused.Message != "unknown host build01" {
				t.Errorf("err = %#v, want a FilesWriteRefusedError with MaybeReplay %t", err, tc.maybeReplay)
			}
			if n := reads.Load(); n != tc.reads {
				t.Errorf("the client read the export %d times, want %d", n, tc.reads)
			}
		})
	}
}

// TestFilesWriteModifiedMaybeReplay verifies that a 412 after an attempt
// whose outcome was unknown is marked as a possible replay: the generation
// may have moved on through that attempt's own change.
func TestFilesWriteModifiedMaybeReplay(t *testing.T) {
	server, _, reads := newFilesScriptedServer(t, filesCarol, filesDropped, filesModified)
	_, err := newFilesExportsTestClient(t, server.URL).SetFilesExportQuota(context.Background(), "carol", "5f2a91", 1)

	var modified FilesExportModifiedError
	if !errors.As(err, &modified) || !modified.MaybeReplay {
		t.Errorf("err = %#v, want a FilesExportModifiedError marked as a possible replay", err)
	}
	if n := reads.Load(); n != 0 {
		t.Errorf("the client read the export %d times, want 0", n)
	}
}

// TestFilesRetryKeepsTypedError verifies that the last failed attempt is kept
// as filesError types it, so a call whose context ends after a 412 or 422
// still carries the generation, the refusal and whether it may be a replay.
func TestFilesRetryKeepsTypedError(t *testing.T) {
	retry := filesRetry{repeatUnknown: true}
	if !retry.next(nil, nil, io.ErrUnexpectedEOF) {
		t.Fatal("a dropped attempt was not repeated")
	}
	if retry.next(&http.Response{StatusCode: http.StatusUnprocessableEntity}, []byte(`{"code": "NodeRefused", "message": "refused", "refusal": "unknown host build01"}`), nil) {
		t.Fatal("a 422 was repeated")
	}
	var refused FilesWriteRefusedError
	if !errors.As(retry.lastErr, &refused) || refused.Refusal != "unknown host build01" || !refused.MaybeReplay || refused.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("lastErr = %#v, want a FilesWriteRefusedError marked as a possible replay", retry.lastErr)
	}
}

// TestFilesWriteRepeatThenModified verifies, end to end, that a write repeated
// after an answer filesRetry decoded ends with the error of the final answer:
// a 412 that reaches the caller as a FilesExportModifiedError carrying the
// export's generation, whether the first answer came before the server acted
// or left the outcome unknown.
func TestFilesWriteRepeatThenModified(t *testing.T) {
	modified := filesScriptedReply{
		http.StatusPreconditionFailed,
		`{"code": "ExportModified", "message": "changed", "requestId": "18B3", "generation": "5f2c44"}`,
	}
	for name, first := range map[string]filesScriptedReply{
		"throttled": {http.StatusTooManyRequests, `too many requests`},
		"slow_down": {http.StatusServiceUnavailable, `{"code": "SlowDown", "message": "slow down"}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server, writes, _ := newFilesScriptedServer(t, filesCarol, first, modified)
			_, err := newFilesExportsTestClient(t, server.URL).SetFilesExportQuota(context.Background(), "carol", "5f2a91", 1)

			var got FilesExportModifiedError
			if !errors.As(err, &got) {
				t.Fatalf("err = %v (%T), want a FilesExportModifiedError", err, err)
			}
			if got.Generation != "5f2c44" || got.RequestID != "18B3" || got.StatusCode != http.StatusPreconditionFailed {
				t.Errorf("error = %+v, want the final answer's generation, request id and status", got)
			}
			if n := writes.Load(); n != 2 {
				t.Errorf("the server received %d writes, want 2", n)
			}
		})
	}
}

// TestFilesErrorResponseWithoutBody verifies that a missing response is
// reported as one rather than read.
func TestFilesErrorResponseWithoutBody(t *testing.T) {
	for _, resp := range []*http.Response{nil, {StatusCode: http.StatusBadGateway}} {
		if code := ToErrorResponse(filesErrorResponse(resp, false)).Code; code != "InvalidArgument" {
			t.Errorf("code = %q, want InvalidArgument", code)
		}
	}
}

// TestFilesErrorResponse verifies that the one decode filesErrorResponse makes
// builds the ErrorResponse httpRespToErrorResponse does, for a JSON, an XML and
// a plain-text body, that a 412 also carries the generation, and a 422 the
// refusal, each left empty when it is not a string.
func TestFilesErrorResponse(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body       string
		generation FilesGeneration
		refusal    string
	}{
		{http.StatusConflict, `{"code": "ExportInUse", "message": "in use", "requestId": "18B3"}`, "", ""},
		{http.StatusConflict, `<Error><Code>ExportInUse</Code><Message>in use</Message></Error>`, "", ""},
		{http.StatusGatewayTimeout, `gateway timeout`, "", ""},
		{http.StatusPreconditionFailed, `{"code": "ExportModified", "message": "changed", "generation": "5f2c44"}`, "5f2c44", ""},
		{http.StatusPreconditionFailed, `{"code": "ExportModified", "message": "changed", "generation": 7}`, "", ""},
		{http.StatusUnprocessableEntity, `{"code": "NodeRefused", "message": "refused", "refusal": "unknown host build01"}`, "", "unknown host build01"},
		{http.StatusUnprocessableEntity, `{"code": "NodeRefused", "message": "refused", "refusal": 7}`, "", ""},
	} {
		answer := func() *http.Response {
			return &http.Response{
				Status: fmt.Sprintf("%d %s", tc.status, http.StatusText(tc.status)), StatusCode: tc.status,
				Body: io.NopCloser(strings.NewReader(tc.body)),
			}
		}
		err := filesErrorResponse(answer(), false)
		want := ToErrorResponse(httpRespToErrorResponse(answer()))
		if got := ToErrorResponse(err); got != want {
			t.Errorf("%s: error = %+v, want %+v", tc.body, got, want)
		}
		var modified FilesExportModifiedError
		if errors.As(err, &modified) != (tc.status == http.StatusPreconditionFailed) || modified.Generation != tc.generation {
			t.Errorf("%s: err = %#v, want generation %q", tc.body, err, tc.generation)
		}
		var refused FilesWriteRefusedError
		if errors.As(err, &refused) != (tc.status == http.StatusUnprocessableEntity) || refused.Refusal != tc.refusal {
			t.Errorf("%s: err = %#v, want refusal %q", tc.body, err, tc.refusal)
		}
	}
}

// TestRemoveFilesExportAlreadyRemoved verifies that a 404 is read as an
// earlier attempt's remove only when an earlier attempt's outcome is unknown.
// A 429 comes before the server acts, so a 404 after it is the error it says:
// a mistyped export is not reported as removed. A 503 SlowDown may come after
// the remove landed, so it leaves the outcome unknown.
func TestRemoveFilesExportAlreadyRemoved(t *testing.T) {
	slowDown := filesScriptedReply{http.StatusServiceUnavailable, `{"code": "SlowDown", "message": "slow down"}`}
	throttled := filesScriptedReply{http.StatusTooManyRequests, `too many requests`}
	nodeUnreachable := filesScriptedReply{http.StatusServiceUnavailable, `{"code": "NodeUnreachable", "message": "node03 did not answer"}`}
	nodeBusy := filesScriptedReply{http.StatusServiceUnavailable, `{"code": "NodeBusy", "message": "could not take the config lock of node03 in time"}`}

	for _, tc := range []struct {
		name    string
		replies []filesScriptedReply
		// code is the error the call ends in, and empty when it reports the
		// export already removed.
		code   string
		writes int
	}{
		{"dropped", []filesScriptedReply{filesDropped, filesNotFound}, "", 2},
		{"bad_gateway", []filesScriptedReply{{http.StatusBadGateway, `bad gateway`}, filesNotFound}, "", 2},
		// A node gave up waiting, and the remove may have landed.
		{"gateway_timeout", []filesScriptedReply{{http.StatusGatewayTimeout, `gateway timeout`}, filesNotFound}, "", 2},
		{"dropped_then_slow_down", []filesScriptedReply{filesDropped, slowDown, filesNotFound}, "", 3},
		// The remove is recorded, and completes when the node answers, so it
		// is not repeated.
		{"node_unreachable", []filesScriptedReply{nodeUnreachable, filesNotFound}, FilesErrNodeUnreachable, 1},
		{"slow_down", []filesScriptedReply{slowDown, filesNotFound}, "", 2},
		{"throttled", []filesScriptedReply{throttled, filesNotFound}, FilesErrExportNotFound, 2},
		// NodeBusy comes before the server acts, as a 429 does.
		{"node_busy", []filesScriptedReply{nodeBusy, filesNotFound}, FilesErrExportNotFound, 2},
		{"first_attempt", []filesScriptedReply{filesNotFound}, FilesErrExportNotFound, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server, writes, _ := newFilesScriptedServer(t, filesCarol, tc.replies...)
			got, err := newFilesExportsTestClient(t, server.URL).RemoveFilesExport(context.Background(),
				"carol", "5f2a91", FilesRemoveOptions{Purge: true})
			if tc.code == "" {
				if err != nil || !got.AlreadyRemoved {
					t.Errorf("reply = %+v, err = %v, want AlreadyRemoved", got, err)
				}
			} else if ToErrorResponse(err).Code != tc.code || got.AlreadyRemoved {
				t.Errorf("reply = %+v, err = %v, want %s", got, err, tc.code)
			}
			if n := int(writes.Load()); n != tc.writes {
				t.Errorf("the server received %d writes, want %d", n, tc.writes)
			}
		})
	}
}

// TestFilesExportKeepsUnknownRuleValues verifies that a value a newer server
// adds to a rule, whether an access type, a client form or a member, fails no
// read, which would leave the caller without the generation every write
// needs. A read, edit and write cycle sends each back unchanged.
func TestFilesExportKeepsUnknownRuleValues(t *testing.T) {
	const rules = `[{"clients": ["10.1.2.0/24"], "accessType": "ro", "squash": "all"},
    {"clients": ["~ldap:ops"], "accessType": "rwx"}]`
	server, _ := newFilesJSONServer(t, http.StatusOK, `{"name": "carol", "exportID": 104, "generation": "5f2c44",
  "accessRules": `+rules+`}`)
	client := newFilesExportsTestClient(t, server.URL)
	got, err := client.GetFilesExport(context.Background(), "carol")
	if err != nil {
		t.Fatalf("GetFilesExport: %v", err)
	}
	if got.Generation != "5f2c44" || len(got.AccessRules) != 2 || got.AccessRules[0].Access != filesaccess.RO ||
		got.AccessRules[1].Access != "rwx" || got.AccessRules[1].Clients[0].Kind() != filesaccess.Unrecognized {
		t.Errorf("reply = %+v", got)
	}

	list, _ := newFilesJSONServer(t, http.StatusOK, `{"exports": [{"name": "carol", "accessRules": `+rules+`}]}`)
	if l, err := newFilesExportsTestClient(t, list.URL).ListFilesExports(context.Background(), FilesListOptions{}); err != nil || len(l.Exports) != 1 {
		t.Errorf("ListFilesExports = %+v, %v", l, err)
	}

	// Put a rule ahead of the two read, and send the list back.
	first, err := filesaccess.ParseClient("10.9.9.9")
	if err != nil {
		t.Fatal(err)
	}
	edited, err := filesaccess.NewRules(append([]FilesAccessRule{{Clients: []filesaccess.Client{first}, Access: filesaccess.None}},
		got.AccessRules...))
	if err != nil {
		t.Fatalf("NewRules: %v", err)
	}
	write, seen := newFilesJSONServer(t, http.StatusOK, `{"name": "carol", "exportID": 104, "ruleCount": 3}`)
	if _, err := newFilesExportsTestClient(t, write.URL).SetFilesExportAccess(context.Background(), "carol", got.Generation, edited); err != nil {
		t.Fatalf("SetFilesExportAccess: %v", err)
	}
	want := `{"rules":[{"clients":["10.9.9.9"],"accessType":"none"},` +
		`{"accessType":"ro","clients":["10.1.2.0/24"],"squash":"all"},` +
		`{"clients":["~ldap:ops"],"accessType":"rwx"}]}`
	if body := string((*seen)[0].body); body != want {
		t.Errorf("body = %s, want %s", body, want)
	}
}

// TestAddFilesExportAcceptsAny2xx verifies that an add answered with any 2xx
// status is reported as the success it is.
func TestAddFilesExportAcceptsAny2xx(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusCreated, http.StatusAccepted} {
		server, seen := newFilesJSONServer(t, status, `{"name": "carol", "exportID": 104, "status": "pending"}`)
		got, err := newFilesExportsTestClient(t, server.URL).AddFilesExport(context.Background(),
			FilesExportSpec{Name: "carol", Pseudo: "/home/carol"})
		if err != nil || got.ExportID != 104 {
			t.Errorf("status %d: reply = %+v, err = %v", status, got, err)
		}
		if len(*seen) != 1 {
			t.Errorf("status %d: the server received %d requests, want 1", status, len(*seen))
		}
	}
}

// TestFilesWriteAcceptsBodylessSuccess verifies that a 2xx reply without a
// body, such as a 204, is a success rather than a decode error, and that a body
// cut short still fails.
func TestFilesWriteAcceptsBodylessSuccess(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusOK, http.StatusAccepted} {
		server, _ := newFilesJSONServer(t, status, ``)
		if _, err := newFilesExportsTestClient(t, server.URL).ClearFilesExportAccess(context.Background(), "carol", "5f2a91"); err != nil {
			t.Errorf("status %d without a body: %v", status, err)
		}
	}

	server, _ := newFilesJSONServer(t, http.StatusOK, `{"name": "carol"`)
	if _, err := newFilesExportsTestClient(t, server.URL).ClearFilesExportAccess(context.Background(), "carol", "5f2a91"); err == nil {
		t.Error("a truncated body should fail")
	}
}

// TestAddFilesExportRefusesReservedNames verifies that an export is never
// created under a name no other method can reach it by.
func TestAddFilesExportRefusesReservedNames(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusAccepted, `{}`)
	client := newFilesExportsTestClient(t, server.URL)
	for _, name := range []string{"stats", ".", ".."} {
		if _, err := client.AddFilesExport(context.Background(), FilesExportSpec{Name: name, Pseudo: "/home/carol"}); err == nil {
			t.Errorf("AddFilesExport(%q) should fail", name)
		}
	}
	_, err := client.AddFilesExport(context.Background(), FilesExportSpec{Pseudo: "/home/carol"})
	if err == nil || err.Error() != "an export name is required" {
		t.Errorf("AddFilesExport without a name: err = %v, want an export name is required", err)
	}
	if len(*seen) != 0 {
		t.Errorf("the server received %d requests, want 0", len(*seen))
	}
}

// TestSetFilesExportQuotaRequest verifies that a quota of zero, which clears
// the limit, is sent rather than omitted, and that the §4 sample reply decodes.
func TestSetFilesExportQuotaRequest(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK,
		`{"name": "carol", "exportID": 104, "generation": "5f2b07", "previousBytes": 10737418240, "currentBytes": 0, "usedBytes": 1288490188}`)

	got, err := newFilesExportsTestClient(t, server.URL).SetFilesExportQuota(context.Background(), "carol", "5f2a91", 0)
	if err != nil {
		t.Fatalf("SetFilesExportQuota: %v", err)
	}
	req := (*seen)[0]
	if want := "/minio/admin/files/v1/exports/carol/quota"; req.method != http.MethodPut || req.path != want {
		t.Errorf("sent %s %s, want PUT %s", req.method, req.path, want)
	}
	if string(req.body) != `{"quotaBytes":0}` {
		t.Errorf("body = %s, want {\"quotaBytes\":0}", req.body)
	}
	if got.ExportID != 104 || got.Generation != "5f2b07" || got.PreviousBytes != 10737418240 || got.CurrentBytes != 0 ||
		got.UsedBytes == nil || *got.UsedBytes != 1288490188 {
		t.Errorf("reply = %+v", got)
	}
}

// TestSetFilesExportAccessRequest verifies that the rule list reaches the
// server exactly as given, in order and never sorted, since the order is the
// policy.
func TestSetFilesExportAccessRequest(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK,
		`{"name": "carol", "exportID": 104, "previousRuleCount": 0, "ruleCount": 3}`)
	client := newFilesExportsTestClient(t, server.URL)

	rules := mustFilesRules("10.20.9.0/24 none\n" +
		"10.20.4.8,10.20.4.7 rw\n" +
		"* ro\n")
	got, err := client.SetFilesExportAccess(context.Background(), "104", "5f2a91", rules)
	if err != nil {
		t.Fatalf("SetFilesExportAccess: %v", err)
	}
	req := (*seen)[0]
	if want := "/minio/admin/files/v1/exports/104/access"; req.method != http.MethodPut || req.path != want {
		t.Errorf("sent %s %s, want PUT %s", req.method, req.path, want)
	}
	if keys := jsonKeys(t, req.body); !slices.Equal(keys, []string{"rules"}) {
		t.Errorf("body keys = %v, want [rules]", keys)
	}
	var sent filesAccessBody
	if err := json.Unmarshal(req.body, &sent); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if !slices.EqualFunc(sent.Rules.All(), rules.All(), FilesAccessRule.Equal) {
		t.Errorf("the server received %+v, want %+v", sent.Rules.All(), rules.All())
	}
	if got.PreviousRuleCount != 0 || got.RuleCount != 3 {
		t.Errorf("reply = %+v", got)
	}

	// An empty list is not a way to clear: ClearFilesExportAccess is.
	if _, err := client.SetFilesExportAccess(context.Background(), "carol", "5f2a91", filesaccess.Rules{}); err == nil {
		t.Error("SetFilesExportAccess with no rules should fail")
	}
	if len(*seen) != 1 {
		t.Errorf("the server received %d requests, want 1", len(*seen))
	}
}

// TestClearFilesExportAccessRequest verifies that clearing sends a DELETE with
// no body.
func TestClearFilesExportAccessRequest(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK,
		`{"name": "carol", "exportID": 104, "previousRuleCount": 3, "ruleCount": 0}`)

	got, err := newFilesExportsTestClient(t, server.URL).ClearFilesExportAccess(context.Background(), "carol", "5f2a91")
	if err != nil {
		t.Fatalf("ClearFilesExportAccess: %v", err)
	}
	req := (*seen)[0]
	if want := "/minio/admin/files/v1/exports/carol/access"; req.method != http.MethodDelete || req.path != want || len(req.body) != 0 {
		t.Errorf("sent %s %s with body %q, want DELETE %s with none", req.method, req.path, req.body, want)
	}
	if got.PreviousRuleCount != 3 || got.RuleCount != 0 {
		t.Errorf("reply = %+v", got)
	}
}

// TestRemoveFilesExportRequest verifies that force and purge are sent only
// when asked for.
func TestRemoveFilesExportRequest(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, `{"name": "carol", "exportID": 104}`)
	client := newFilesExportsTestClient(t, server.URL)

	for _, tc := range []struct {
		opts  FilesRemoveOptions
		query url.Values
	}{
		{FilesRemoveOptions{}, url.Values{}},
		{FilesRemoveOptions{Force: true}, url.Values{"force": {"true"}}},
		{FilesRemoveOptions{Force: true, Purge: true}, url.Values{"force": {"true"}, "purge": {"true"}}},
	} {
		got, err := client.RemoveFilesExport(context.Background(), "carol", "5f2a91", tc.opts)
		if err != nil {
			t.Fatalf("RemoveFilesExport(%+v): %v", tc.opts, err)
		}
		req := (*seen)[len(*seen)-1]
		if want := "/minio/admin/files/v1/exports/carol"; req.method != http.MethodDelete || req.path != want {
			t.Errorf("sent %s %s, want DELETE %s", req.method, req.path, want)
		}
		if !reflect.DeepEqual(req.query, tc.query) {
			t.Errorf("RemoveFilesExport(%+v) query = %v, want %v", tc.opts, req.query, tc.query)
		}
		if got.Name != "carol" || got.ExportID != 104 {
			t.Errorf("reply = %+v", got)
		}
	}
}

// TestFilesWriteRefusesLocally verifies that no write reaches the server for a
// token that names no export.
func TestFilesWriteRefusesLocally(t *testing.T) {
	server, seen := newFilesJSONServer(t, http.StatusOK, `{}`)
	client := newFilesExportsTestClient(t, server.URL)
	ctx := context.Background()
	rules := mustFilesRules("* rw")

	for _, export := range []string{"", "stats"} {
		for name, call := range map[string]func() error{
			"quota":  func() error { _, err := client.SetFilesExportQuota(ctx, export, "5f2a91", 1); return err },
			"access": func() error { _, err := client.SetFilesExportAccess(ctx, export, "5f2a91", rules); return err },
			"clear":  func() error { _, err := client.ClearFilesExportAccess(ctx, export, "5f2a91"); return err },
			"remove": func() error {
				_, err := client.RemoveFilesExport(ctx, export, "5f2a91", FilesRemoveOptions{})
				return err
			},
			"add": func() error {
				_, err := client.AddFilesExport(ctx, FilesExportSpec{Name: export, Pseudo: "/home/carol"})
				return err
			},
		} {
			if err := call(); err == nil {
				t.Errorf("%s(%q) should fail", name, export)
			}
		}
	}
	if len(*seen) != 0 {
		t.Errorf("the server received %d requests, want 0", len(*seen))
	}
}

// TestFilesWriteErrorCode verifies that a refused write reaches the caller
// with the server's code.
func TestFilesWriteErrorCode(t *testing.T) {
	ctx := context.Background()
	add := func(c *AdminClient) error {
		_, err := c.AddFilesExport(ctx, FilesExportSpec{Name: "carol", Pseudo: "/home/carol"})
		return err
	}
	remove := func(c *AdminClient) error {
		_, err := c.RemoveFilesExport(ctx, "carol", "5f2a91", FilesRemoveOptions{})
		return err
	}
	quota := func(c *AdminClient) error {
		_, err := c.SetFilesExportQuota(ctx, "carol", "5f2a91", 1)
		return err
	}
	for _, tc := range []struct {
		status int
		code   string
		call   func(*AdminClient) error
	}{
		{http.StatusConflict, FilesErrExportAlreadyExists, add},
		{http.StatusConflict, FilesErrExportIDsExhausted, add},
		{http.StatusConflict, FilesErrExportInUse, remove},
		{http.StatusConflict, FilesErrExportRemoving, quota},
		{http.StatusUnprocessableEntity, FilesErrNodeRefused, quota},
	} {
		server, seen := newFilesJSONServer(t, tc.status, `{"code": "`+tc.code+`", "message": "refused"}`)
		err := tc.call(newFilesExportsTestClient(t, server.URL))
		if resp := ToErrorResponse(err); resp.Code != tc.code || resp.StatusCode != tc.status {
			t.Errorf("err = %v, status %d, want code %s, status %d", err, resp.StatusCode, tc.code, tc.status)
		}
		if len(*seen) != 1 {
			t.Errorf("%s: the server received %d requests, want 1", tc.code, len(*seen))
		}
	}
}

// filesReadAt is a read of export 104 holding quota and rules, at applied,
// with refusal, whose last change was decided at changedAt. A serving export
// is at generation 5f2c44, and a removing one at changedAt, which a remove
// keeps.
func filesReadAt(quota uint64, rules string, applied bool, refusal string, changedAt FilesGeneration, status FilesExportPhase) filesScriptedReply {
	if rules == "" {
		rules = "[]"
	}
	generation := FilesGeneration("5f2c44")
	if status == FilesExportRemoving {
		generation = changedAt
	}
	return filesScriptedReply{http.StatusOK, fmt.Sprintf(`{"name": "carol", "exportID": 104, "generation": %q, "changedAt": %q,
		"node": "node03", "status": %q, "quotaBytes": %d, "accessRules": %s, "applied": %t, "refusal": %q}`,
		generation, changedAt, status, quota, rules, applied, refusal)}
}

// filesWrittenAt is the generation filesWritesByID names, and filesOtherAt
// one another caller's change was decided at.
const (
	filesWrittenAt FilesGeneration = "5f2a91"
	filesOtherAt   FilesGeneration = "5f2b07"
)

const filesCatchAllRules = `[{"clients": ["*"], "accessType": "rw"}]`

// filesWritesByID calls the quota and access writes on export 104, by id,
// asking for a limit of 1 and the rule "* rw". A reconciled reply carries no
// generation, though the read has one: it may include another caller's write.
func filesWritesByID(ctx context.Context, client *AdminClient) map[string]func() (bool, error) {
	rules := mustFilesRules("* rw")
	return map[string]func() (bool, error){
		"quota": func() (bool, error) {
			change, err := client.SetFilesExportQuota(ctx, "104", "5f2a91", 1)
			return change.Reconciled && change.Generation == "" && change.CurrentBytes == 1 && change.ExportID == 104, err
		},
		"access": func() (bool, error) {
			change, err := client.SetFilesExportAccess(ctx, "104", "5f2a91", rules)
			return change.Reconciled && change.Generation == "" && change.RuleCount == 1 && change.ExportID == 104, err
		},
		"clear": func() (bool, error) {
			change, err := client.ClearFilesExportAccess(ctx, "104", "5f2a91")
			return change.Reconciled && change.Generation == "" && change.RuleCount == 0 && change.ExportID == 104, err
		},
	}
}

// TestFilesWriteReconcilesByRead verifies that a quota or access write that
// fails once an attempt's outcome was unknown reads the export by id: an
// export holding the change, taken by its node, is a success marked
// Reconciled; one its node has not taken is a FilesNotAppliedError carrying
// the node's refusal only when its last change was decided at the generation
// the write named and is not a remove; any other export leaves the write's own
// error.
func TestFilesWriteReconcilesByRead(t *testing.T) {
	internalError := filesScriptedReply{http.StatusInternalServerError, `{"code": "InternalError", "message": "internal error"}`}
	nodeRefused := filesScriptedReply{http.StatusUnprocessableEntity, `{"code": "NodeRefused", "message": "unknown host build01"}`}
	for _, tc := range []struct {
		name string
		// held says whether the read holds each write's change: a limit of
		// 1, the rule "* rw", and, for a clear, no rule.
		held      bool
		applied   bool
		refusal   string
		changedAt FilesGeneration
		status    FilesExportPhase
		last      filesScriptedReply
		// want is the code the call ends in, and empty for a success.
		want string
	}{
		{"modified_applied", true, true, "", filesOtherAt, FilesExportServing, filesModified, ""},
		// After a 412 the change not taken was decided at the write's
		// generation, so it is this change, or one identical to it.
		{"modified_not_applied", true, false, "", filesWrittenAt, FilesExportServing, filesModified, FilesErrChangeNotApplied},
		// Another write landed after this one: the change not taken, and its
		// refusal, are that write's.
		{"modified_other_refused", true, false, "unknown host build01", filesOtherAt, FilesExportServing, filesModified, FilesErrExportModified},
		{"internal_refused", true, false, "unknown host build01", filesWrittenAt, FilesExportServing, internalError, FilesErrChangeNotApplied},
		{"internal_pending", true, false, "", filesWrittenAt, FilesExportServing, internalError, FilesErrChangeNotApplied},
		{"internal_other_pending", true, false, "", filesOtherAt, FilesExportServing, internalError, FilesErrInternalError},
		// Another caller removed the export at the generation this write
		// named, which already held its change: the pending change is the
		// remove.
		{"internal_other_removing", true, false, "", filesWrittenAt, FilesExportRemoving, internalError, FilesErrInternalError},
		// A repeat of a recorded change meets the node's refusal too, and the
		// change stays recorded.
		{"node_refused_replay", true, false, "unknown host build01", filesWrittenAt, FilesExportServing, nodeRefused, FilesErrChangeNotApplied},
		// A first request the node refused records nothing.
		{"node_refused_fresh", false, true, "", filesOtherAt, FilesExportServing, nodeRefused, FilesErrNodeRefused},
		{"modified_elsewhere", false, true, "", filesOtherAt, FilesExportServing, filesModified, FilesErrExportModified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, name := range []string{"quota", "access", "clear"} {
				quota, rules := uint64(7), `[{"clients": ["10.1.2.9"], "accessType": "ro"}]`
				if tc.held {
					quota, rules = 1, filesCatchAllRules
					if name == "clear" {
						rules = "[]"
					}
				}
				server, writes, reads := newFilesScriptedServer(t, filesReadAt(quota, rules, tc.applied, tc.refusal, tc.changedAt, tc.status), filesDropped, tc.last)
				ok, err := filesWritesByID(context.Background(), newFilesExportsTestClient(t, server.URL))[name]()
				switch {
				case tc.want == "" && (err != nil || !ok):
					t.Errorf("%s: ok = %v, err = %v, want a reconciled success", name, ok, err)
				case tc.want != "" && ToErrorResponse(err).Code != tc.want:
					t.Errorf("%s: err = %v, want code %s", name, err, tc.want)
				}
				if tc.want == FilesErrExportModified {
					var modified FilesExportModifiedError
					if !errors.As(err, &modified) {
						t.Errorf("%s: err = %#v, want the FilesExportModifiedError", name, err)
					}
				}
				if tc.want == FilesErrChangeNotApplied {
					var notApplied FilesNotAppliedError
					if !errors.As(err, &notApplied) || notApplied.Export.Node != "node03" || notApplied.Export.Refusal != tc.refusal {
						t.Errorf("%s: err = %#v, want the export as read", name, err)
					}
					if !strings.Contains(err.Error(), "node03") || !strings.Contains(err.Error(), tc.refusal) {
						t.Errorf("%s: message %q, want the node and its reason", name, err)
					}
					if code := ToErrorResponse(notApplied.Cause).Code; code != ToErrorResponse(httpRespToErrorResponseFor(tc.last)).Code {
						t.Errorf("%s: cause code = %q, want the last answer's", name, code)
					}
					if tc.last == nodeRefused {
						var refused FilesWriteRefusedError
						if !errors.As(notApplied.Cause, &refused) || !refused.MaybeReplay {
							t.Errorf("%s: cause = %#v, want a FilesWriteRefusedError marked as a possible replay", name, notApplied.Cause)
						}
					}
					var modified FilesExportModifiedError
					if errors.As(err, &modified) {
						t.Errorf("%s: err = %#v reads as a FilesExportModifiedError, want only ChangeNotApplied", name, err)
					}
				}
				if writes.Load() != 2 || reads.Load() != 1 {
					t.Errorf("%s: %d writes and %d reads, want 2 and 1", name, writes.Load(), reads.Load())
				}
			}
		})
	}
}

// TestFilesErrorStatusCode verifies that an error carries the status it was
// answered with, also when the body is not an error document, as a proxy's
// is not.
func TestFilesErrorStatusCode(t *testing.T) {
	for _, reply := range []filesScriptedReply{
		{http.StatusNotFound, `404 page not found`},
		{http.StatusBadGateway, `<html>bad gateway</html>`},
		{http.StatusForbidden, `{"Code": "InvalidAccessKeyId", "Message": "denied"}`},
	} {
		if got := ToErrorResponse(httpRespToErrorResponseFor(reply)).StatusCode; got != reply.status {
			t.Errorf("%s: status = %d, want %d", reply.body, got, reply.status)
		}
	}
	if out, _ := json.Marshal(ErrorResponse{Code: "SlowDown", StatusCode: http.StatusServiceUnavailable}); strings.Contains(string(out), "503") {
		t.Errorf("the status is encoded: %s", out)
	}
}

// httpRespToErrorResponseFor decodes reply as the client decodes an answer.
func httpRespToErrorResponseFor(reply filesScriptedReply) error {
	return httpRespToErrorResponse(&http.Response{StatusCode: reply.status, Body: io.NopCloser(strings.NewReader(reply.body))})
}

// TestFilesWriteReconcilesLastUnknown verifies that a write whose repeats ran
// out on answers that leave the outcome unknown reads the export too.
func TestFilesWriteReconcilesLastUnknown(t *testing.T) {
	saved := MaxRetry
	MaxRetry = 1
	t.Cleanup(func() { MaxRetry = saved })

	gatewayTimeout := filesScriptedReply{http.StatusGatewayTimeout, `gateway timeout`}
	for _, last := range []filesScriptedReply{gatewayTimeout, filesDropped} {
		server, _, reads := newFilesScriptedServer(t, filesReadAt(1, filesCatchAllRules, true, "", filesWrittenAt, FilesExportServing), last)
		ok, err := filesWritesByID(context.Background(), newFilesExportsTestClient(t, server.URL))["quota"]()
		if err != nil || !ok {
			t.Errorf("%d: ok = %v, err = %v, want a reconciled success", last.status, ok, err)
		}
		if reads.Load() != 1 {
			t.Errorf("%d: %d reads, want 1", last.status, reads.Load())
		}
	}

	// A repeat that meets NodeBusy may wait on the lock the first attempt,
	// which went on to apply the change, still holds: the read settles it.
	MaxRetry = 2
	nodeBusy := filesScriptedReply{http.StatusServiceUnavailable, `{"code": "NodeBusy", "message": "could not take the config lock of node03 in time"}`}
	server, _, reads := newFilesScriptedServer(t, filesReadAt(1, filesCatchAllRules, true, "", filesWrittenAt, FilesExportServing), gatewayTimeout, nodeBusy)
	ok, err := filesWritesByID(context.Background(), newFilesExportsTestClient(t, server.URL))["quota"]()
	if err != nil || !ok || reads.Load() != 1 {
		t.Errorf("504 then NodeBusy: ok = %v, err = %v, %d reads, want a reconciled success", ok, err, reads.Load())
	}
	MaxRetry = 1

	// A server that does not report applied cannot say the node has not
	// taken the change, so a read holding it is the write's success.
	unreported := filesScriptedReply{http.StatusOK, `{"name": "carol", "exportID": 104, "generation": "5f2c44",
		"changedAt": "` + string(filesWrittenAt) + `", "node": "node03", "status": "serving", "quotaBytes": 1, "accessRules": []}`}
	server, _, reads = newFilesScriptedServer(t, unreported, gatewayTimeout)
	ok, err = filesWritesByID(context.Background(), newFilesExportsTestClient(t, server.URL))["quota"]()
	if err != nil || !ok || reads.Load() != 1 {
		t.Errorf("applied unreported: ok = %v, err = %v, %d reads, want a reconciled success", ok, err, reads.Load())
	}
}

// TestFilesWriteReconcileSkips verifies the cases with no read: a refusal the
// server answers before acting, an export named by name, whose read could find
// another export added under that name, and a first attempt.
func TestFilesWriteReconcileSkips(t *testing.T) {
	removing := filesScriptedReply{http.StatusConflict, `{"code": "ExportRemoving", "message": "being removed"}`}
	read := filesReadAt(1, filesCatchAllRules, true, "", filesWrittenAt, FilesExportServing)

	// A node refusal on a first attempt is the server's answer for the
	// change, which it did not record.
	nodeRefused := filesScriptedReply{http.StatusUnprocessableEntity, `{"code": "NodeRefused", "message": "unknown host build01"}`}
	for _, name := range []string{"quota", "access", "clear", "remove"} {
		server, _, reads := newFilesScriptedServer(t, filesReadAt(1, filesCatchAllRules, false, "unknown host build01", filesWrittenAt, FilesExportServing), nodeRefused)
		client := newFilesExportsTestClient(t, server.URL)
		var err error
		if name == "remove" {
			_, err = client.RemoveFilesExport(context.Background(), "104", "5f2a91", FilesRemoveOptions{})
		} else {
			_, err = filesWritesByID(context.Background(), client)[name]()
		}
		if ToErrorResponse(err).Code != FilesErrNodeRefused {
			t.Errorf("%s node refusal: err = %v, want code %s", name, err, FilesErrNodeRefused)
		}
		if reads.Load() != 0 {
			t.Errorf("%s node refusal: %d reads, want 0", name, reads.Load())
		}
	}

	server, _, reads := newFilesScriptedServer(t, read, filesDropped, removing)
	if _, err := filesWritesByID(context.Background(), newFilesExportsTestClient(t, server.URL))["quota"](); ToErrorResponse(err).Code != FilesErrExportRemoving {
		t.Errorf("refusal: err = %v", err)
	}
	server2, _, reads2 := newFilesScriptedServer(t, read, filesDropped, filesModified)
	if _, err := newFilesExportsTestClient(t, server2.URL).SetFilesExportQuota(context.Background(), "carol", "5f2a91", 1); ToErrorResponse(err).Code != FilesErrExportModified {
		t.Errorf("name: err = %v", err)
	}
	server3, _, reads3 := newFilesScriptedServer(t, read, filesModified)
	if _, err := filesWritesByID(context.Background(), newFilesExportsTestClient(t, server3.URL))["quota"](); ToErrorResponse(err).Code != FilesErrExportModified {
		t.Errorf("first attempt: err = %v", err)
	}
	if n := reads.Load() + reads2.Load() + reads3.Load(); n != 0 {
		t.Errorf("the client read the export %d times, want 0", n)
	}
}

// TestRemoveFilesExportReconciles verifies that a remove that fails once an
// attempt's outcome was unknown reads the export: gone is AlreadyRemoved, and
// removing at the generation the remove named, with the Purge it asked for, is
// a FilesNotAppliedError, by name too, while removing at another generation or
// with another Purge leaves the write's error.
func TestRemoveFilesExportReconciles(t *testing.T) {
	saved := MaxRetry
	MaxRetry = 2
	t.Cleanup(func() { MaxRetry = saved })

	internalError := filesScriptedReply{http.StatusInternalServerError, `{"code": "InternalError", "message": "internal error"}`}
	nodeRefused := filesScriptedReply{http.StatusUnprocessableEntity, `{"code": "NodeRefused", "message": "config refused"}`}
	removingAt := func(generation string, purge bool) filesScriptedReply {
		return filesScriptedReply{http.StatusOK, fmt.Sprintf(`{"name": "carol", "exportID": 104, "generation": %q, "changedAt": %[1]q,
			"node": "node03", "status": "removing", "purge": %t, "refusal": "config refused"}`, generation, purge)}
	}
	gatewayTimeout := filesScriptedReply{http.StatusGatewayTimeout, `gateway timeout`}
	for _, tc := range []struct {
		name  string
		purge bool
		read  filesScriptedReply
		last  filesScriptedReply
		want  string
		freed bool
	}{
		{"internal_removing", false, removingAt("5f2a91", false), internalError, FilesErrChangeNotApplied, false},
		{"internal_purging", true, removingAt("5f2a91", true), internalError, FilesErrChangeNotApplied, false},
		// Another caller removed the export at the same generation without
		// Purge: no purge is recorded.
		{"internal_other_purge", true, removingAt("5f2a91", false), internalError, FilesErrInternalError, false},
		{"internal_other_generation", false, removingAt("5f2d13", false), internalError, FilesErrInternalError, false},
		// A repeat of a recorded remove meets the node's refusal too, and the
		// remove stays recorded.
		{"node_refused_replay", true, removingAt("5f2a91", true), nodeRefused, FilesErrChangeNotApplied, false},
		{"timed_out_gone", false, filesNotFound, gatewayTimeout, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _, reads := newFilesScriptedServer(t, tc.read, filesDropped, tc.last)
			got, err := newFilesExportsTestClient(t, server.URL).RemoveFilesExport(context.Background(), "carol", "5f2a91", FilesRemoveOptions{Force: true, Purge: tc.purge})
			if tc.freed {
				if err != nil || !got.AlreadyRemoved {
					t.Errorf("reply = %+v, err = %v, want AlreadyRemoved", got, err)
				}
			} else if ToErrorResponse(err).Code != tc.want {
				t.Errorf("err = %v, want code %s", err, tc.want)
			}
			if reads.Load() != 1 {
				t.Errorf("%d reads, want 1", reads.Load())
			}
		})
	}
}

// TestFilesWriteReconcileReadsOnce verifies that the read after a write whose
// outcome is unknown is sent once, though GetFilesExport repeats a read after
// these answers: the write has used up its own repeats, and a failed read
// leaves the write's error.
func TestFilesWriteReconcileReadsOnce(t *testing.T) {
	internalError := filesScriptedReply{http.StatusInternalServerError, `{"code": "InternalError", "message": "internal error"}`}
	unavailable := filesScriptedReply{http.StatusServiceUnavailable, `{"code": "SlowDown", "message": "slow down"}`}
	gatewayTimeout := filesScriptedReply{http.StatusGatewayTimeout, `gateway timeout`}
	for _, read := range []filesScriptedReply{unavailable, gatewayTimeout} {
		server, writes, reads := newFilesScriptedServer(t, read, filesDropped, internalError)
		client := newFilesExportsTestClient(t, server.URL)
		if _, err := filesWritesByID(context.Background(), client)["quota"](); ToErrorResponse(err).Code != FilesErrInternalError {
			t.Errorf("quota after read %d: err = %v, want code %s", read.status, err, FilesErrInternalError)
		}
		writes.Store(0)
		if _, err := client.RemoveFilesExport(context.Background(), "104", "5f2a91", FilesRemoveOptions{}); ToErrorResponse(err).Code != FilesErrInternalError {
			t.Errorf("remove after read %d: err = %v, want code %s", read.status, err, FilesErrInternalError)
		}
		if n := reads.Load(); n != 2 {
			t.Errorf("read %d: %d reads, want one per write", read.status, n)
		}
	}
}

// TestFilesRefusedBeforeActing verifies the codes a caller may take as
// settled: the server answered before acting, or said the change is recorded.
func TestFilesRefusedBeforeActing(t *testing.T) {
	for _, code := range []string{FilesErrInvalidRequest, FilesErrExportAlreadyExists, FilesErrNotImplemented, FilesErrNodeUnreachable} {
		if !FilesRefusedBeforeActing(code) {
			t.Errorf("%s: not refused before acting", code)
		}
	}
	// A NodeBusy repeat may follow an attempt that took effect, and still
	// holds the node's lock, so it settles nothing.
	for _, code := range []string{FilesErrNodeRefused, FilesErrExportModified, FilesErrInternalError, FilesErrNodeBusy, "SlowDown", ""} {
		if FilesRefusedBeforeActing(code) {
			t.Errorf("%q: refused before acting, but may follow an attempt that took effect", code)
		}
	}
}

// TestFilesExportRefusal verifies that a read carries the node's refusal.
func TestFilesExportRefusal(t *testing.T) {
	var export FilesExport
	if err := json.Unmarshal([]byte(`{"name": "carol", "applied": false, "refusal": "unknown host build01"}`), &export); err != nil {
		t.Fatal(err)
	}
	if export.Refusal != "unknown host build01" || export.Applied == nil || *export.Applied {
		t.Errorf("export = %+v", export)
	}
	if out, _ := json.Marshal(FilesExport{Applied: filesBool(true)}); strings.Contains(string(out), "refusal") {
		t.Errorf("an export with no refusal encodes %s", out)
	}
}

// TestFilesExportAppliedUnreported verifies that a server that does not report
// applied leaves it unknown rather than false, and that false is kept apart
// from unknown when encoding.
func TestFilesExportAppliedUnreported(t *testing.T) {
	var export FilesExport
	if err := json.Unmarshal([]byte(`{"name": "carol", "status": "serving"}`), &export); err != nil {
		t.Fatal(err)
	}
	if export.Applied != nil {
		t.Errorf("applied = %v, want nil when the server does not report it", *export.Applied)
	}
	if out, _ := json.Marshal(FilesExport{}); strings.Contains(string(out), "applied") {
		t.Errorf("an export with applied unknown encodes %s", out)
	}
	if out, _ := json.Marshal(FilesExport{Applied: filesBool(false)}); !strings.Contains(string(out), `"applied":false`) {
		t.Errorf("an export not applied encodes %s", out)
	}
}

// filesBool returns a pointer to b.
func filesBool(b bool) *bool {
	return &b
}

// TestFilesWriteEveryErrorBodyCutOff verifies that a repeatable write whose
// every answer has its error body cut off returns the last read error once
// the retries run out, instead of a nil response and no error.
func TestFilesWriteEveryErrorBodyCutOff(t *testing.T) {
	setMaxRetry(t, 2)
	server, requests := cleanupScriptedServer(t, cleanupReply{http.StatusBadGateway, "<html>bad gat", true})

	_, err := newFilesExportsTestClient(t, server.URL).SetFilesExportQuota(context.Background(), "carol", "5f2a91", 1)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err = %v, want the read error io.ErrUnexpectedEOF", err)
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("the server received %d requests, want 2", n)
	}
}
