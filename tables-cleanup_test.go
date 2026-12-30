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
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// collectTablesCleanup runs a cleanup to the end and returns its events and
// the error that ended it.
func collectTablesCleanup(t *testing.T, adm *AdminClient, opts TablesCleanupOptions) ([]TablesCleanupEvent, error) {
	t.Helper()
	var events []TablesCleanupEvent
	for e, err := range adm.TablesCleanup(context.Background(), "lakehouse", opts) {
		if err != nil {
			return events, err
		}
		events = append(events, e)
	}
	return events, nil
}

func cleanupQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	q, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatalf("parse query %q: %v", raw, err)
	}
	return q
}

// A cleanup without prefixes only lists: it sends dry-run=true and no body,
// and returns the streamed events in order.
func TestTablesCleanupListSendsDryRun(t *testing.T) {
	srv, rec := sharingTestServer(t, http.StatusOK,
		`{"candidate":{"prefix":"019/abc","class":"tombstoned","reason":"drop","objects":3,"writtenAfterTombstone":true,"nested":[{"prefix":"019/abc/archive","class":"foreign","writtenAfterTombstone":true}],"nestedTruncated":true}}`+"\n"+
			`{"skipped":{"prefix":"hive/t","reason":"referenced by table sales.copy"}}`+"\n"+
			`{"summary":{"warehouse":"lakehouse","dryRun":true,"candidates":1,"skipped":1}}`+"\n")

	events, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{Prefix: "hive", MinAge: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if rec.method != http.MethodPost || rec.path != "/minio/admin/v4/tables/cleanup" {
		t.Errorf("request = %s %s", rec.method, rec.path)
	}
	q := cleanupQuery(t, rec.query)
	if q.Get("dry-run") != "true" || q.Has("confirm") {
		t.Errorf("query %q: a listing sends dry-run=true and never confirm", rec.query)
	}
	if q.Get("warehouse") != "lakehouse" || q.Get("prefix") != "hive" || q.Get("min-age") != "2h0m0s" {
		t.Errorf("query = %q", rec.query)
	}
	if rec.body != "" {
		t.Errorf("a listing sends no body, got %q", rec.body)
	}
	if len(events) != 3 || events[0].Candidate == nil || events[0].Candidate.Prefix != "019/abc" || !events[0].Candidate.WrittenAfterTombstone ||
		!slices.Equal(events[0].Candidate.Nested, []TablesCleanupNested{{Prefix: "019/abc/archive", Class: TablesCleanupClassForeign, WrittenAfterTombstone: true}}) || !events[0].Candidate.NestedTruncated ||
		events[1].Skipped == nil || events[2].Summary == nil || !events[2].Summary.DryRun {
		t.Fatalf("events = %+v", events)
	}
}

// A cleanup with prefixes deletes: it sends confirm=true with the prefixes in
// the body, and no dry-run or prefix.
func TestTablesCleanupDeleteSendsConfirm(t *testing.T) {
	srv, rec := sharingTestServer(t, http.StatusOK,
		`{"deleted":{"prefix":"019/abc","class":"tombstoned","objects":3}}`+"\n"+
			`{"summary":{"warehouse":"lakehouse","deleted":1,"deletedObjects":3}}`+"\n")

	events, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{Prefixes: []string{"019/abc", "hive/t"}})
	if err != nil {
		t.Fatal(err)
	}
	q := cleanupQuery(t, rec.query)
	if q.Get("confirm") != "true" || q.Has("dry-run") || q.Has("prefix") || q.Has("min-age") {
		t.Errorf("query %q: a delete sends confirm=true only", rec.query)
	}
	if want := `{"prefixes":["019/abc","hive/t"]}`; rec.body != want {
		t.Errorf("body = %q, want %q", rec.body, want)
	}
	if len(events) != 2 || events[0].Deleted == nil || events[1].Summary == nil || events[1].Summary.Deleted != 1 {
		t.Fatalf("events = %+v", events)
	}
}

// A prefix given with a delete is sent, so the server's refusal reaches the
// caller instead of the prefix being dropped.
func TestTablesCleanupDeleteSendsPrefixForTheServerToRefuse(t *testing.T) {
	srv, rec := sharingTestServer(t, http.StatusBadRequest,
		`{"Code":"XMinioAdminInvalidRequest","Message":"prefix limits a dry run; a delete names its prefixes in the body"}`)

	_, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{Prefixes: []string{"019/abc"}, Prefix: "019"})
	if q := cleanupQuery(t, rec.query); q.Get("prefix") != "019" || q.Get("confirm") != "true" {
		t.Errorf("query = %q", rec.query)
	}
	if e := ToErrorResponse(err); e.Code != "XMinioAdminInvalidRequest" {
		t.Fatalf("err = %v, want the server's XMinioAdminInvalidRequest", err)
	}
}

// An error the server sends after the stream started ends the iteration as
// its final error. A delete's error also wraps ErrTablesCleanupOutcomeUnknown:
// the server may have deleted prefixes before it.
func TestTablesCleanupStreamErrorIsTheFinalError(t *testing.T) {
	const msg = "cannot prove that no live table references the prefixes: table sales.t: boom"
	for _, del := range []bool{false, true} {
		t.Run(fmt.Sprintf("delete=%v", del), func(t *testing.T) {
			srv, _ := sharingTestServer(t, http.StatusOK,
				`{"candidate":{"prefix":"019/abc","class":"generated"}}`+"\n"+
					`{"error":"`+msg+`"}`+"\n"+
					`{"summary":{"warehouse":"lakehouse"}}`+"\n")
			var opts TablesCleanupOptions
			if del {
				opts.Prefixes = []string{"019/abc"}
			}

			events, err := collectTablesCleanup(t, testAdminClient(t, srv), opts)
			if err == nil || !strings.HasSuffix(err.Error(), msg) {
				t.Fatalf("err = %v, want the server's error", err)
			}
			if got := errors.Is(err, ErrTablesCleanupOutcomeUnknown); got != del {
				t.Errorf("err = %v, outcome unknown = %v, want %v", err, got, del)
			}
			if len(events) != 1 || events[0].Candidate == nil {
				t.Fatalf("events before the error = %+v", events)
			}
		})
	}
}

// A status other than 200 is returned as an ErrorResponse.
func TestTablesCleanupErrorResponse(t *testing.T) {
	srv, _ := sharingTestServer(t, http.StatusConflict,
		`{"Code":"XMinioTablesCleanupUnverifiable","Message":"cannot prove that no live table references the prefixes"}`)

	events, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{})
	var e ErrorResponse
	if !errors.As(err, &e) || e.Code != "XMinioTablesCleanupUnverifiable" || e.StatusCode != http.StatusConflict {
		t.Fatalf("err = %#v, want an ErrorResponse with the server's code", err)
	}
	if len(events) != 0 {
		t.Fatalf("events = %+v", events)
	}
}

// A busy warehouse is returned at once rather than retried: another delete can
// hold it for longer than the retries last. A delete AIStor answers busy did
// not run.
func TestTablesCleanupBusyIsNotRetried(t *testing.T) {
	for _, del := range []bool{false, true} {
		t.Run(fmt.Sprintf("delete=%v", del), func(t *testing.T) {
			setMaxRetry(t, 2)
			srv, attempts := cleanupScriptedServer(t, aistorReply(http.StatusServiceUnavailable, tablesCleanupBusyCode))
			var opts TablesCleanupOptions
			if del {
				opts.Prefixes = []string{"019/abc"}
			}

			start := time.Now()
			_, err := collectTablesCleanup(t, testAdminClient(t, srv), opts)
			if e := ToErrorResponse(err); e.Code != tablesCleanupBusyCode {
				t.Fatalf("err = %v, want %s", err, tablesCleanupBusyCode)
			}
			if errors.Is(err, ErrTablesCleanupOutcomeUnknown) {
				t.Errorf("err = %v, want a known outcome", err)
			}
			if n := attempts.Load(); n != 1 {
				t.Errorf("the server received %d requests, want 1", n)
			}
			if elapsed := time.Since(start); elapsed >= DefaultRetryUnit {
				t.Errorf("took %v, want no backoff", elapsed)
			}
		})
	}
}

// Any other unavailable answer is retried as executeMethod does by default.
func TestTablesCleanupRetriesOtherUnavailable(t *testing.T) {
	setMaxRetry(t, 2)
	srv, attempts := countingServer(t, http.StatusServiceUnavailable, `{"Code":"XMinioServerNotInitialized"}`)

	_, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{})
	if e := ToErrorResponse(err); e.Code != "XMinioServerNotInitialized" {
		t.Fatalf("err = %v", err)
	}
	if n := attempts.Load(); n != 2 {
		t.Errorf("the server received %d requests, want 2", n)
	}
}

// A caller that stops after the first event gets control back at once,
// without reading the rest of the stream, and the server sees the request
// end, which stops a delete it is running.
func TestTablesCleanupStopsWithoutWaitingForTheStream(t *testing.T) {
	stopped := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"progress":{"phase":"purge","prefix":"019/abc","total":8000}}` + "\n"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-time.After(10 * time.Second):
		}
	}))
	t.Cleanup(srv.Close)

	start := time.Now()
	for e, err := range testAdminClient(t, srv).TablesCleanup(context.Background(), "lakehouse", TablesCleanupOptions{Prefixes: []string{"019/abc"}}) {
		if err != nil || e.Progress == nil {
			t.Fatalf("first event = %+v, %v", e, err)
		}
		break
	}
	if elapsed := time.Since(start); elapsed >= 5*time.Second {
		t.Fatalf("stopping took %v: the rest of the stream was read", elapsed)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not see the request end")
	}
}

// The counts a delete reports beyond the prefix are decoded: the recent
// objects a deleted prefix keeps, what a failed prefix removed before it
// stopped, and the tombstones the run wrote.
func TestTablesCleanupDecodesWhatADeleteChanged(t *testing.T) {
	srv, _ := sharingTestServer(t, http.StatusOK,
		`{"deleted":{"prefix":"019/abc","class":"tombstoned","objects":3,"size":30,"tombstoneKept":true,"recent":2}}`+"\n"+
			`{"failed":{"prefix":"019/def","reason":"object(s) could not be read","objects":5,"size":50}}`+"\n"+
			`{"summary":{"warehouse":"lakehouse","deleted":1,"deletedObjects":8,"deletedSize":80,"failed":1,"tombstonesWritten":2}}`+"\n")

	events, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{Prefixes: []string{"019/abc", "019/def"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 {
		t.Fatalf("events = %+v", events)
	}
	if d := events[0].Deleted; d == nil || d.Recent != 2 || !d.TombstoneKept {
		t.Errorf("deleted = %+v, want 2 recent objects kept with the tombstone", d)
	}
	if f := events[1].Failed; f == nil || f.Prefix != "019/def" || f.Reason == "" || f.Objects != 5 || f.Size != 50 {
		t.Errorf("failed = %+v, want what it removed before it stopped", f)
	}
	if s := events[2].Summary; s == nil || s.TombstonesWritten != 2 {
		t.Errorf("summary = %+v, want 2 tombstones written", s)
	}
}

// A negative minimum age is sent for the server to refuse, rather than
// dropped so that a delete runs with the default age.
func TestTablesCleanupSendsNegativeMinAge(t *testing.T) {
	srv, rec := sharingTestServer(t, http.StatusBadRequest,
		`{"Code":"XMinioAdminInvalidRequest","Message":"min-age must be a duration of at least 1h0m0s"}`)

	events, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{Prefixes: []string{"019/abc"}, MinAge: -time.Hour})
	if q := cleanupQuery(t, rec.query); q.Get("min-age") != "-1h0m0s" {
		t.Errorf("query %q: want min-age=-1h0m0s", rec.query)
	}
	if e := ToErrorResponse(err); e.Code != "XMinioAdminInvalidRequest" {
		t.Fatalf("err = %v, want the server's refusal", err)
	}
	if len(events) != 0 {
		t.Fatalf("events = %+v", events)
	}
}

// A stream that ends without a summary or an error was cut short, and is
// returned as an error so a partial delete is not taken for a finished one.
// A delete's error also wraps ErrTablesCleanupOutcomeUnknown: the server may
// have deleted prefixes it had not yet reported.
func TestTablesCleanupStreamWithoutSummaryIsAnError(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		events int
		cutEOF bool
	}{
		{"after an event", `{"deleted":{"prefix":"019/abc","class":"tombstoned","objects":3}}` + "\n", 1, true},
		{"empty", "", 0, true},
		{"cut mid-line", `{"deleted":{"prefix":"019/ab`, 0, true},
		{"not JSON", "<html>proxy</html>\n", 0, false},
	} {
		for _, del := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/delete=%v", tc.name, del), func(t *testing.T) {
				srv, _ := sharingTestServer(t, http.StatusOK, tc.body)
				var opts TablesCleanupOptions
				if del {
					opts.Prefixes = []string{"019/abc"}
				}
				events, err := collectTablesCleanup(t, testAdminClient(t, srv), opts)
				if err == nil {
					t.Fatal("err = nil, want the stream's error")
				}
				if got := errors.Is(err, io.ErrUnexpectedEOF); got != tc.cutEOF {
					t.Errorf("err = %v, io.ErrUnexpectedEOF = %v, want %v", err, got, tc.cutEOF)
				}
				if got := errors.Is(err, ErrTablesCleanupOutcomeUnknown); got != del {
					t.Errorf("err = %v, outcome unknown = %v, want %v", err, got, del)
				}
				if len(events) != tc.events {
					t.Fatalf("events = %+v, want %d", events, tc.events)
				}
			})
		}
	}
}

// The summary is the last event: the iteration ends with it.
func TestTablesCleanupEndsAtTheSummary(t *testing.T) {
	srv, _ := sharingTestServer(t, http.StatusOK,
		`{"summary":{"warehouse":"lakehouse","dryRun":true}}`+"\n"+
			`{"candidate":{"prefix":"019/abc","class":"generated"}}`+"\n")

	events, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Summary == nil {
		t.Fatalf("events = %+v, want only the summary", events)
	}
}

// retryTablesCleanup keeps the default policy for everything but a busy
// warehouse.
func TestRetryTablesCleanup(t *testing.T) {
	resp := func(status int) *http.Response { return &http.Response{StatusCode: status} }
	for _, tc := range []struct {
		name string
		res  *http.Response
		body string
		err  error
		want bool
	}{
		{"dropped connection", nil, "", io.ErrUnexpectedEOF, true},
		{"busy", resp(http.StatusServiceUnavailable), `{"Code":"XMinioTablesCleanupBusy"}`, nil, false},
		{"other unavailable", resp(http.StatusServiceUnavailable), `{"Code":"XMinioServerNotInitialized"}`, nil, true},
		{"unavailable without a JSON body", resp(http.StatusServiceUnavailable), `<html>proxy</html>`, nil, true},
		{"retryable code on a non-retryable status", resp(http.StatusBadRequest), `{"Code":"SlowDown"}`, nil, true},
		{"bad request", resp(http.StatusBadRequest), `{"Code":"XMinioAdminInvalidRequest"}`, nil, false},
		{"conflict", resp(http.StatusConflict), `{"Code":"XMinioTablesCleanupUnverifiable"}`, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := retryTablesCleanup(tc.res, []byte(tc.body), tc.err); got != tc.want {
				t.Errorf("retryTablesCleanup = %v, want %v", got, tc.want)
			}
		})
	}
}

// cleanupReply is one answer of cleanupScriptedServer. A zero status closes
// the connection without an answer, and cut closes it partway through body.
// A nonempty id is sent as the X-Amz-Request-Id header.
type cleanupReply struct {
	status int
	body   string
	cut    bool
	id     string
}

// cleanupRequestID is the request id AIStor answers with in these tests.
const cleanupRequestID = "18A2F6D3C1B0E4A7"

// aistorReply is the error AIStor answers with before a delete runs: a JSON
// body carrying code and the request id it also sends as a header.
func aistorReply(status int, code string) cleanupReply {
	body := `{"Code":"` + code + `","Message":"refused","RequestId":"` + cleanupRequestID + `","HostId":"dd9025bab4ad464b"}`
	return cleanupReply{status: status, body: body, id: cleanupRequestID}
}

// cleanupScriptedServer answers the nth request with replies[n], and every
// later one with the last reply. It returns the server and its request count.
func cleanupScriptedServer(t *testing.T, replies ...cleanupReply) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		reply := replies[min(int(n.Add(1))-1, len(replies)-1)]
		if reply.status == 0 || reply.cut {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			if reply.cut {
				fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nContent-Length: %d\r\n\r\n%s",
					reply.status, http.StatusText(reply.status), len(reply.body)+100, reply.body)
			}
			conn.Close()
			return
		}
		if reply.id != "" {
			w.Header().Set("X-Amz-Request-Id", reply.id)
		}
		w.WriteHeader(reply.status)
		io.WriteString(w, reply.body)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

const cleanupDoneStream = `{"summary":{"warehouse":"lakehouse"}}` + "\n"

// A delete is sent again only after AIStor answered that it was still
// starting. An answer is AIStor's only when its body carries a code and the
// request id of its X-Amz-Request-Id header: AIStor's 4xx and busy answers
// end the call with their own error. Any other answer, which a proxy could
// have sent after losing AIStor's, ends the call with the answer wrapped in
// ErrTablesCleanupOutcomeUnknown, so the caller does not take a repeat's
// summary for the first attempt's and knows to list the warehouse.
func TestTablesCleanupDeleteIsNotRepeatedWhenItMayHaveRun(t *testing.T) {
	const otherID = "18A2F6D3C1B0FFFF"
	withID := func(r cleanupReply, id string) cleanupReply { r.id = id; return r }
	for _, tc := range []struct {
		name     string
		first    cleanupReply
		requests int32
		unknown  bool
		code     string // the code the returned ErrorResponse keeps, if any
	}{
		// Answers AIStor proves it sent.
		{"aistor 400", aistorReply(http.StatusBadRequest, "XMinioAdminInvalidRequest"), 1, false, "XMinioAdminInvalidRequest"},
		{"aistor 403", aistorReply(http.StatusForbidden, "AccessDenied"), 1, false, "AccessDenied"},
		{"aistor 408", aistorReply(http.StatusRequestTimeout, "RequestTimeout"), 1, false, "RequestTimeout"},
		{"aistor 409", aistorReply(http.StatusConflict, "XMinioTablesCleanupUnverifiable"), 1, false, "XMinioTablesCleanupUnverifiable"},
		{"aistor 426", aistorReply(http.StatusUpgradeRequired, "XMinioAdminVersionMismatch"), 1, false, "XMinioAdminVersionMismatch"},
		{"aistor XML 403", cleanupReply{http.StatusForbidden, `<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<Error><Code>RequestTimeTooSkewed</Code><Message>skewed</Message><RequestId>` + cleanupRequestID + `</RequestId></Error>`, false, cleanupRequestID}, 1, false, "RequestTimeTooSkewed"},
		{"aistor busy", aistorReply(http.StatusServiceUnavailable, "XMinioTablesCleanupBusy"), 1, false, "XMinioTablesCleanupBusy"},
		{"aistor not initialized", aistorReply(http.StatusServiceUnavailable, "XMinioServerNotInitialized"), 2, false, ""},
		{"aistor 500", aistorReply(http.StatusInternalServerError, "InternalError"), 1, true, "InternalError"},
		{"aistor 503 SlowDown", aistorReply(http.StatusServiceUnavailable, "SlowDown"), 1, true, "SlowDown"},
		{"aistor busy on a 502", aistorReply(http.StatusBadGateway, "XMinioTablesCleanupBusy"), 1, true, "XMinioTablesCleanupBusy"},
		{"aistor not initialized on a 502", aistorReply(http.StatusBadGateway, "XMinioServerNotInitialized"), 1, true, "XMinioServerNotInitialized"},

		// Answers a proxy could send.
		{"dropped connection", cleanupReply{}, 1, true, ""},
		{"gateway 408", cleanupReply{http.StatusRequestTimeout, `{"Code":"RequestTimeout","Message":"upstream timed out"}`, false, ""}, 1, true, "RequestTimeout"},
		{"gateway 408 HTML", cleanupReply{http.StatusRequestTimeout, "<html>408 Request Time-out</html>", false, ""}, 1, true, ""},
		{"gateway 400", cleanupReply{http.StatusBadRequest, `{"Code":"XMinioAdminInvalidRequest"}`, false, ""}, 1, true, "XMinioAdminInvalidRequest"},
		{"gateway 403 HTML", cleanupReply{http.StatusForbidden, "<html>forbidden</html>", false, ""}, 1, true, ""},
		{"gateway 429", cleanupReply{http.StatusTooManyRequests, `{"Code":"SlowDown"}`, false, ""}, 1, true, "SlowDown"},
		{"gateway 503 with its own code", cleanupReply{http.StatusServiceUnavailable, `{"code":"ServiceUnavailable","message":"upstream connection lost"}`, false, ""}, 1, true, "ServiceUnavailable"},
		{"gateway 503 without a body", cleanupReply{http.StatusServiceUnavailable, "", false, ""}, 1, true, ""},
		{"gateway 502", cleanupReply{http.StatusBadGateway, "<html>bad gateway</html>", false, ""}, 1, true, ""},
		{"gateway 504", cleanupReply{http.StatusGatewayTimeout, `{"Code":"GatewayTimeout"}`, false, ""}, 1, true, "GatewayTimeout"},
		{"gateway 204", cleanupReply{http.StatusNoContent, "", false, ""}, 1, true, ""},
		{"gateway 202", cleanupReply{http.StatusAccepted, `{"Code":"Accepted"}`, false, ""}, 1, true, ""},
		{"busy without an id", cleanupReply{http.StatusServiceUnavailable, `{"Code":"XMinioTablesCleanupBusy"}`, false, ""}, 1, true, "XMinioTablesCleanupBusy"},
		{"not initialized without an id", cleanupReply{http.StatusServiceUnavailable, `{"Code":"XMinioServerNotInitialized"}`, false, ""}, 1, true, "XMinioServerNotInitialized"},
		{"id only in the body", withID(aistorReply(http.StatusBadRequest, "XMinioAdminInvalidRequest"), ""), 1, true, "XMinioAdminInvalidRequest"},
		{"id only in the header", cleanupReply{http.StatusBadRequest, `{"Code":"XMinioAdminInvalidRequest"}`, false, cleanupRequestID}, 1, true, "XMinioAdminInvalidRequest"},
		{"id mismatch", withID(aistorReply(http.StatusBadRequest, "XMinioAdminInvalidRequest"), otherID), 1, true, "XMinioAdminInvalidRequest"},
		{"not initialized with an id mismatch", withID(aistorReply(http.StatusServiceUnavailable, "XMinioServerNotInitialized"), otherID), 1, true, "XMinioServerNotInitialized"},
		{"matching id without a code", cleanupReply{http.StatusBadRequest, `{"RequestId":"` + cleanupRequestID + `"}`, false, cleanupRequestID}, 1, true, ""},
		{"HTML with an id header", cleanupReply{http.StatusBadRequest, "<html>bad request</html>", false, cleanupRequestID}, 1, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setMaxRetry(t, 2)
			srv, requests := cleanupScriptedServer(t, tc.first, cleanupReply{http.StatusOK, cleanupDoneStream, false, ""})

			_, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{Prefixes: []string{"019/abc"}})
			if n := requests.Load(); n != tc.requests {
				t.Errorf("the server received %d requests, want %d", n, tc.requests)
			}
			if got := errors.Is(err, ErrTablesCleanupOutcomeUnknown); got != tc.unknown {
				t.Errorf("err = %v, outcome unknown = %v, want %v", err, got, tc.unknown)
			}
			if tc.requests == 2 {
				if err != nil {
					t.Fatalf("err = %v, want the repeat's summary", err)
				}
				return
			}
			if err == nil {
				t.Fatal("a delete that was not repeated returned no error")
			}
			if tc.first.status == 0 {
				return
			}
			var e ErrorResponse
			if !errors.As(err, &e) || e.StatusCode != tc.first.status {
				t.Fatalf("err = %#v, want the answer's ErrorResponse with status %d", err, tc.first.status)
			}
			if tc.code != "" && e.Code != tc.code {
				t.Errorf("code = %q, want %q", e.Code, tc.code)
			}
		})
	}
}

// A delete does not follow a redirect, which would send it again without the
// retry policy deciding: the redirect is its answer, of unknown outcome.
func TestTablesCleanupDeleteDoesNotFollowRedirects(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			setMaxRetry(t, 2)
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				if requests.Add(1) == 1 {
					http.Redirect(w, r, r.URL.String(), status)
					return
				}
				io.WriteString(w, cleanupDoneStream)
			}))
			t.Cleanup(srv.Close)

			_, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{Prefixes: []string{"019/abc"}})
			if n := requests.Load(); n != 1 {
				t.Errorf("the server received %d requests, want 1", n)
			}
			if !errors.Is(err, ErrTablesCleanupOutcomeUnknown) {
				t.Errorf("err = %v, want ErrTablesCleanupOutcomeUnknown", err)
			}
			if e := ToErrorResponse(err); e.StatusCode != status {
				t.Errorf("err = %v, want the %d answer", err, status)
			}
		})
	}
}

// A 426 does not send a delete again on the previous admin API version unless
// the retry policy repeats it, which it never does for a 426.
func TestTablesCleanupDeleteDoesNotFallBackOnUpgradeRequired(t *testing.T) {
	for _, tc := range []struct {
		name    string
		first   cleanupReply
		unknown bool
	}{
		{"gateway", cleanupReply{http.StatusUpgradeRequired, `{"Code":"UpgradeRequired"}`, false, ""}, true},
		{"aistor", aistorReply(http.StatusUpgradeRequired, "XMinioAdminVersionMismatch"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setMaxRetry(t, 2)
			var (
				mu    sync.Mutex
				paths []string
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				mu.Lock()
				paths = append(paths, r.URL.Path)
				first := len(paths) == 1
				mu.Unlock()
				if first {
					if tc.first.id != "" {
						w.Header().Set("X-Amz-Request-Id", tc.first.id)
					}
					w.WriteHeader(tc.first.status)
					io.WriteString(w, tc.first.body)
					return
				}
				io.WriteString(w, cleanupDoneStream)
			}))
			t.Cleanup(srv.Close)

			_, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{Prefixes: []string{"019/abc"}})
			mu.Lock()
			defer mu.Unlock()
			if len(paths) != 1 {
				t.Errorf("the server received %v, want only the first request", paths)
			}
			if got := errors.Is(err, ErrTablesCleanupOutcomeUnknown); got != tc.unknown {
				t.Errorf("err = %v, outcome unknown = %v, want %v", err, got, tc.unknown)
			}
			if e := ToErrorResponse(err); e.StatusCode != http.StatusUpgradeRequired {
				t.Errorf("err = %v, want the 426", err)
			}
		})
	}
}

// A delete the caller cancels while it waits for the answer may have run, and
// one that found no server to connect to did not.
func TestTablesCleanupDeleteCanceledOrRefused(t *testing.T) {
	t.Run("canceled", func(t *testing.T) {
		setMaxRetry(t, 2)
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			requests.Add(1)
			<-r.Context().Done()
		}))
		t.Cleanup(srv.Close)
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()

		var err error
		for _, err = range testAdminClient(t, srv).TablesCleanup(ctx, "lakehouse", TablesCleanupOptions{Prefixes: []string{"019/abc"}}) {
			if err != nil {
				break
			}
		}
		if !errors.Is(err, ErrTablesCleanupOutcomeUnknown) || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v, want the context's error wrapped in ErrTablesCleanupOutcomeUnknown", err)
		}
		if n := requests.Load(); n != 1 {
			t.Errorf("the server received %d requests, want 1", n)
		}
	})
	t.Run("connection refused", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		adm := testAdminClient(t, srv)
		srv.Close()

		_, err := collectTablesCleanup(t, adm, TablesCleanupOptions{Prefixes: []string{"019/abc"}})
		if err == nil || errors.Is(err, ErrTablesCleanupOutcomeUnknown) {
			t.Errorf("err = %v, want the dial error without ErrTablesCleanupOutcomeUnknown", err)
		}
	})
}

// An error answer whose body is cut off cannot show it came from AIStor before
// the delete ran, so the delete is not repeated and its outcome is unknown. A
// listing is repeated.
func TestTablesCleanupErrorBodyCutOff(t *testing.T) {
	for _, first := range []cleanupReply{
		{http.StatusBadGateway, "<html>bad gat", true, ""},
		{http.StatusGatewayTimeout, `{"Code":"GatewayTi`, true, ""},
		{http.StatusBadRequest, `{"Code":"XMinioAdminInv`, true, ""},
	} {
		t.Run(strconv.Itoa(first.status), func(t *testing.T) {
			setMaxRetry(t, 2)
			srv, requests := cleanupScriptedServer(t, first, cleanupReply{http.StatusOK, cleanupDoneStream, false, ""})

			_, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{Prefixes: []string{"019/abc"}})
			if !errors.Is(err, ErrTablesCleanupOutcomeUnknown) {
				t.Errorf("delete err = %v, want ErrTablesCleanupOutcomeUnknown", err)
			}
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("delete err = %v, want the read error io.ErrUnexpectedEOF", err)
			}
			if n := requests.Load(); n != 1 {
				t.Errorf("the server received %d delete requests, want 1", n)
			}

			requests.Store(0)
			if _, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{}); err != nil {
				t.Fatalf("listing err = %v, want the repeat's summary", err)
			}
			if n := requests.Load(); n != 2 {
				t.Errorf("the server received %d listing requests, want 2", n)
			}
		})
	}
}

// The error a delete of unknown outcome wraps still carries the answer.
func TestTablesCleanupOutcomeUnknownKeepsTheAnswer(t *testing.T) {
	srv, _ := cleanupScriptedServer(t, cleanupReply{http.StatusGatewayTimeout, `{"Code":"GatewayTimeout","Message":"upstream timed out"}`, false, ""})

	_, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{Prefixes: []string{"019/abc"}})
	if !errors.Is(err, ErrTablesCleanupOutcomeUnknown) {
		t.Fatalf("err = %v, want ErrTablesCleanupOutcomeUnknown", err)
	}
	if e := ToErrorResponse(err); e.Code != "GatewayTimeout" || e.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("ToErrorResponse = %+v, want the 504's code and status", e)
	}
}

// A listing changes nothing, so it keeps the default retries.
func TestTablesCleanupListIsRepeated(t *testing.T) {
	for _, first := range []cleanupReply{{}, {http.StatusBadGateway, "<html>bad gateway</html>", false, ""}} {
		t.Run(fmt.Sprint(first.status), func(t *testing.T) {
			setMaxRetry(t, 2)
			srv, requests := cleanupScriptedServer(t, first, cleanupReply{http.StatusOK, cleanupDoneStream, false, ""})

			if _, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{}); err != nil {
				t.Fatal(err)
			}
			if n := requests.Load(); n != 2 {
				t.Errorf("the server received %d requests, want 2", n)
			}
		})
	}
}

// The delete policy itself, including the attempts a test server cannot
// produce: one that never got a connection.
func TestTablesCleanupDeleteRetry(t *testing.T) {
	resp := func(status int, id string) *http.Response {
		res := &http.Response{StatusCode: status, Header: make(http.Header)}
		if id != "" {
			res.Header.Set("X-Amz-Request-Id", id)
		}
		return res
	}
	const id = cleanupRequestID
	aistor := func(code string) string {
		return `{"Code":"` + code + `","RequestId":"` + id + `"}`
	}
	dialErr := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no route to host")}
	for _, tc := range []struct {
		name    string
		res     *http.Response
		body    string
		err     error
		repeat  bool
		unknown bool
	}{
		{"not sent", nil, "", &requestNotSentError{err: io.ErrUnexpectedEOF}, true, false},
		{"failed dial", nil, "", dialErr, true, false},
		{"dropped after sending", nil, "", io.ErrUnexpectedEOF, false, true},
		{"context ended after sending", nil, "", context.Canceled, false, true},

		{"aistor not initialized", resp(http.StatusServiceUnavailable, id), aistor("XMinioServerNotInitialized"), nil, true, false},
		{"aistor busy", resp(http.StatusServiceUnavailable, id), aistor("XMinioTablesCleanupBusy"), nil, false, false},
		{"aistor 400", resp(http.StatusBadRequest, id), aistor("XMinioAdminInvalidRequest"), nil, false, false},
		{"aistor 403", resp(http.StatusForbidden, id), aistor("AccessDenied"), nil, false, false},
		{"aistor 408", resp(http.StatusRequestTimeout, id), aistor("RequestTimeout"), nil, false, false},
		{"aistor 409", resp(http.StatusConflict, id), aistor("XMinioTablesCleanupUnverifiable"), nil, false, false},
		{"aistor XML 403", resp(http.StatusForbidden, id), "<Error><Code>RequestTimeTooSkewed</Code><RequestId>" + id + "</RequestId></Error>", nil, false, false},
		{"aistor 500", resp(http.StatusInternalServerError, id), aistor("InternalError"), nil, false, true},
		{"aistor 503 SlowDown", resp(http.StatusServiceUnavailable, id), aistor("SlowDown"), nil, false, true},
		{"aistor busy on a 502", resp(http.StatusBadGateway, id), aistor("XMinioTablesCleanupBusy"), nil, false, true},
		{"aistor 3xx", resp(http.StatusMultipleChoices, id), aistor("Redirect"), nil, false, true},

		{"gateway 408", resp(http.StatusRequestTimeout, ""), `{"Code":"RequestTimeout"}`, nil, false, true},
		{"gateway 4xx not JSON", resp(http.StatusRequestEntityTooLarge, ""), "<html>too large</html>", nil, false, true},
		{"gateway 429", resp(http.StatusTooManyRequests, ""), `{"Code":"SlowDown"}`, nil, false, true},
		{"gateway 503 with its own code", resp(http.StatusServiceUnavailable, ""), `{"code":"ServiceUnavailable"}`, nil, false, true},
		{"gateway 504", resp(http.StatusGatewayTimeout, ""), "", nil, false, true},
		{"gateway 3xx", resp(http.StatusTemporaryRedirect, ""), "", nil, false, true},
		{"busy without an id", resp(http.StatusServiceUnavailable, ""), `{"Code":"XMinioTablesCleanupBusy"}`, nil, false, true},
		{"not initialized without an id", resp(http.StatusServiceUnavailable, ""), `{"Code":"XMinioServerNotInitialized"}`, nil, false, true},
		{"id mismatch", resp(http.StatusBadRequest, "18A2F6D3C1B0FFFF"), aistor("XMinioAdminInvalidRequest"), nil, false, true},
		{"id only in the header", resp(http.StatusBadRequest, id), `{"Code":"XMinioAdminInvalidRequest"}`, nil, false, true},
		{"matching id without a code", resp(http.StatusBadRequest, id), `{"RequestId":"` + id + `"}`, nil, false, true},
		{"not JSON with an id header", resp(http.StatusBadRequest, id), "<html>", nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r tablesCleanupDeleteRetry
			if got := r.next(tc.res, []byte(tc.body), tc.err); got != tc.repeat || r.unknown != tc.unknown {
				t.Errorf("next = %v, unknown = %v; want %v, %v", got, r.unknown, tc.repeat, tc.unknown)
			}
		})
	}
}

// When every attempt's error body is cut off and the hook repeats each one,
// the last read error is returned once the retries run out.
func TestTablesCleanupEveryErrorBodyCutOff(t *testing.T) {
	setMaxRetry(t, 2)
	srv, requests := cleanupScriptedServer(t, cleanupReply{http.StatusBadGateway, "<html>bad gat", true, ""})

	_, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err = %v, want the read error io.ErrUnexpectedEOF", err)
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("the server received %d requests, want 2", n)
	}
}
