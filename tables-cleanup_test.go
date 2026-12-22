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
	"strconv"
	"strings"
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
		`{"candidate":{"prefix":"019/abc","class":"tombstoned","reason":"drop","objects":3}}`+"\n"+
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
	if len(events) != 3 || events[0].Candidate == nil || events[0].Candidate.Prefix != "019/abc" ||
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
// hold it for longer than the retries last.
func TestTablesCleanupBusyIsNotRetried(t *testing.T) {
	setMaxRetry(t, 2)
	srv, attempts := countingServer(t, http.StatusServiceUnavailable,
		`{"Code":"XMinioTablesCleanupBusy","Message":"another cleanup or a registration holds this warehouse; retry the request"}`)

	start := time.Now()
	_, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{Prefixes: []string{"019/abc"}})
	if e := ToErrorResponse(err); e.Code != tablesCleanupBusyCode {
		t.Fatalf("err = %v, want %s", err, tablesCleanupBusyCode)
	}
	if n := attempts.Load(); n != 1 {
		t.Errorf("the server received %d requests, want 1", n)
	}
	if elapsed := time.Since(start); elapsed >= DefaultRetryUnit {
		t.Errorf("took %v, want no backoff", elapsed)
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
type cleanupReply struct {
	status int
	body   string
	cut    bool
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
		w.WriteHeader(reply.status)
		io.WriteString(w, reply.body)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

const cleanupDoneStream = `{"summary":{"warehouse":"lakehouse"}}` + "\n"

// A delete is sent again only after AIStor answered that it was still
// starting. Any answer a proxy could have sent after losing AIStor's, even JSON
// with a code, ends the call with ErrTablesCleanupOutcomeUnknown, so the caller
// does not take a repeat's summary for the first attempt's. A 4xx refused the
// request itself, so it ends the call with its own error.
func TestTablesCleanupDeleteIsNotRepeatedWhenItMayHaveRun(t *testing.T) {
	for _, tc := range []struct {
		name     string
		first    cleanupReply
		requests int32
		unknown  bool
	}{
		{"dropped connection", cleanupReply{}, 1, true},
		{"proxy 502", cleanupReply{http.StatusBadGateway, "<html>bad gateway</html>", false}, 1, true},
		{"proxy 504", cleanupReply{http.StatusGatewayTimeout, `{"Code":"GatewayTimeout"}`, false}, 1, true},
		{"503 without a code", cleanupReply{http.StatusServiceUnavailable, "upstream unavailable", false}, 1, true},
		{"503 JSON without a code", cleanupReply{http.StatusServiceUnavailable, `{"message":"no healthy upstream"}`, false}, 1, true},
		{"5xx SlowDown", cleanupReply{http.StatusServiceUnavailable, `{"Code":"SlowDown"}`, false}, 1, true},
		{"gateway 503 with its own code", cleanupReply{http.StatusServiceUnavailable, `{"code":"ServiceUnavailable","message":"upstream connection lost"}`, false}, 1, true},
		{"500 with a code", cleanupReply{http.StatusInternalServerError, `{"Code":"InternalError"}`, false}, 1, true},
		{"not initialized behind a 502", cleanupReply{http.StatusBadGateway, `{"Code":"XMinioServerNotInitialized"}`, false}, 1, true},
		{"success other than 200", cleanupReply{http.StatusNoContent, "", false}, 1, true},
		{"server not initialized", cleanupReply{http.StatusServiceUnavailable, `{"Code":"XMinioServerNotInitialized"}`, false}, 2, false},
		{"4xx SlowDown", cleanupReply{http.StatusTooManyRequests, `{"Code":"SlowDown"}`, false}, 1, false},
		{"request timeout", cleanupReply{http.StatusRequestTimeout, `{"Code":"RequestTimeout"}`, false}, 1, false},
		{"busy", cleanupReply{http.StatusServiceUnavailable, `{"Code":"XMinioTablesCleanupBusy"}`, false}, 1, false},
		{"refused", cleanupReply{http.StatusBadRequest, `{"Code":"XMinioAdminInvalidRequest"}`, false}, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setMaxRetry(t, 2)
			srv, requests := cleanupScriptedServer(t, tc.first, cleanupReply{http.StatusOK, cleanupDoneStream, false})

			_, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{Prefixes: []string{"019/abc"}})
			if n := requests.Load(); n != tc.requests {
				t.Errorf("the server received %d requests, want %d", n, tc.requests)
			}
			if got := errors.Is(err, ErrTablesCleanupOutcomeUnknown); got != tc.unknown {
				t.Errorf("err = %v, outcome unknown = %v, want %v", err, got, tc.unknown)
			}
			if tc.requests == 1 && err == nil {
				t.Fatal("a delete that was not repeated returned no error")
			}
			if tc.requests == 2 && err != nil {
				t.Fatalf("err = %v, want the repeat's summary", err)
			}
		})
	}
}

// An error answer whose body is cut off cannot show it came from AIStor before
// the delete ran, so the delete is not repeated and its outcome is unknown. A
// listing is repeated.
func TestTablesCleanupErrorBodyCutOff(t *testing.T) {
	for _, first := range []cleanupReply{
		{http.StatusBadGateway, "<html>bad gat", true},
		{http.StatusGatewayTimeout, `{"Code":"GatewayTi`, true},
		{http.StatusBadRequest, `{"Code":"XMinioAdminInv`, true},
	} {
		t.Run(strconv.Itoa(first.status), func(t *testing.T) {
			setMaxRetry(t, 2)
			srv, requests := cleanupScriptedServer(t, first, cleanupReply{http.StatusOK, cleanupDoneStream, false})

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
	srv, _ := cleanupScriptedServer(t, cleanupReply{http.StatusGatewayTimeout, `{"Code":"GatewayTimeout","Message":"upstream timed out"}`, false})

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
	for _, first := range []cleanupReply{{}, {http.StatusBadGateway, "<html>bad gateway</html>", false}} {
		t.Run(fmt.Sprint(first.status), func(t *testing.T) {
			setMaxRetry(t, 2)
			srv, requests := cleanupScriptedServer(t, first, cleanupReply{http.StatusOK, cleanupDoneStream, false})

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
	resp := func(status int) *http.Response { return &http.Response{StatusCode: status} }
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
		{"502 with a code", resp(http.StatusBadGateway), `{"Code":"XMinioServerNotInitialized"}`, nil, false, true},
		{"504", resp(http.StatusGatewayTimeout), "", nil, false, true},
		{"not JSON", resp(http.StatusServiceUnavailable), "<html>", nil, false, true},
		{"JSON without a code", resp(http.StatusServiceUnavailable), `{"message":"no healthy upstream"}`, nil, false, true},
		{"5xx RequestTimeout", resp(http.StatusServiceUnavailable), `{"Code":"RequestTimeout"}`, nil, false, true},
		{"gateway 503 with its own code", resp(http.StatusServiceUnavailable), `{"code":"ServiceUnavailable"}`, nil, false, true},
		{"500 with a code", resp(http.StatusInternalServerError), `{"Code":"InternalError"}`, nil, false, true},
		{"busy behind a 502", resp(http.StatusBadGateway), `{"Code":"XMinioTablesCleanupBusy"}`, nil, false, true},
		{"3xx", resp(http.StatusMultipleChoices), "", nil, false, true},
		{"server not initialized", resp(http.StatusServiceUnavailable), `{"Code":"XMinioServerNotInitialized"}`, nil, true, false},
		{"4xx RequestTimeout", resp(http.StatusRequestTimeout), `{"Code":"RequestTimeout"}`, nil, false, false},
		{"4xx not JSON", resp(http.StatusRequestEntityTooLarge), "<html>too large</html>", nil, false, false},
		{"busy", resp(http.StatusServiceUnavailable), `{"Code":"XMinioTablesCleanupBusy"}`, nil, false, false},
		{"refused", resp(http.StatusConflict), `{"Code":"XMinioTablesCleanupUnverifiable"}`, nil, false, false},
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
	srv, requests := cleanupScriptedServer(t, cleanupReply{http.StatusBadGateway, "<html>bad gat", true})

	_, err := collectTablesCleanup(t, testAdminClient(t, srv), TablesCleanupOptions{})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err = %v, want the read error io.ErrUnexpectedEOF", err)
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("the server received %d requests, want 2", n)
	}
}
