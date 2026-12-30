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
	"iter"
	"net/http"
	"net/url"
	"time"
)

// Classes of an unreferenced warehouse prefix, by the evidence that the
// catalog left it.
const (
	TablesCleanupClassTombstoned = "tombstoned" // holds a .deleted tombstone
	TablesCleanupClassCatalog    = "catalog"    // metadata this warehouse wrote, no tombstone
	TablesCleanupClassGenerated  = "generated"  // a generated location without metadata
	TablesCleanupClassForeign    = "foreign"    // Iceberg metadata no AIStor catalog wrote
)

// TablesCleanupCandidate is a warehouse prefix that nothing references.
type TablesCleanupCandidate struct {
	Prefix       string    `json:"prefix"`
	Class        string    `json:"class"`
	Reason       string    `json:"reason,omitempty"`
	DeletedAt    string    `json:"deletedAt,omitempty"`
	Namespace    string    `json:"namespace,omitempty"`
	Name         string    `json:"name,omitempty"`
	Objects      int64     `json:"objects"`
	Size         int64     `json:"size"`
	LastModified time.Time `json:"lastModified"`

	// WrittenAfterTombstone is set when a tombstoned prefix holds objects
	// modified after its tombstone's deletedAt: another catalog may still
	// write there.
	WrittenAfterTombstone bool `json:"writtenAfterTombstone,omitempty"`

	// Nested names the table locations inside the prefix, which a delete
	// removes with it, up to 100; NestedTruncated is set when there are more.
	Nested          []TablesCleanupNested `json:"nested,omitempty"`
	NestedTruncated bool                  `json:"nestedTruncated,omitempty"`
}

// TablesCleanupNested is a table location inside a candidate prefix.
type TablesCleanupNested struct {
	Prefix                string `json:"prefix"`
	Class                 string `json:"class"`
	WrittenAfterTombstone bool   `json:"writtenAfterTombstone,omitempty"`
}

// TablesCleanupSkipped is a prefix the cleanup left alone, and why.
type TablesCleanupSkipped struct {
	Prefix string `json:"prefix"`
	Reason string `json:"reason"`
}

// TablesCleanupStopped is a registry entry whose metadata pointer is gone: a
// removal that stopped after deleting the pointer. Sending the same DELETE
// again finishes it.
type TablesCleanupStopped struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Prefix    string `json:"prefix"`
}

// TablesCleanupDeleted is a prefix a delete removed.
type TablesCleanupDeleted struct {
	Prefix        string `json:"prefix"`
	Class         string `json:"class"`
	Objects       int64  `json:"objects"`
	Size          int64  `json:"size"`
	TombstoneKept bool   `json:"tombstoneKept"`
	// Recent counts the objects written within the minimum age while the
	// prefix was deleted. They are left in place with its tombstones, so the
	// prefix is not empty.
	Recent int64 `json:"recent,omitempty"`
}

// TablesCleanupFailed is a prefix whose delete stopped, with what it had
// removed by then.
type TablesCleanupFailed struct {
	Prefix  string `json:"prefix"`
	Reason  string `json:"reason"`
	Objects int64  `json:"objects,omitempty"`
	Size    int64  `json:"size,omitempty"`
}

// TablesCleanupProgress reports a long step of the cleanup.
type TablesCleanupProgress struct {
	Phase  string `json:"phase"`
	Prefix string `json:"prefix,omitempty"`
	Done   int64  `json:"done"`
	Total  int64  `json:"total,omitempty"`
}

// TablesCleanupSummary is the last event of a cleanup.
type TablesCleanupSummary struct {
	Warehouse        string `json:"warehouse"`
	DryRun           bool   `json:"dryRun"`
	Candidates       int    `json:"candidates"`
	CandidateObjects int64  `json:"candidateObjects"`
	CandidateSize    int64  `json:"candidateSize"`
	Skipped          int    `json:"skipped"`
	Stopped          int    `json:"stopped"`
	Deleted          int    `json:"deleted"`
	DeletedObjects   int64  `json:"deletedObjects"`
	DeletedSize      int64  `json:"deletedSize"`
	Failed           int    `json:"failed"`
	// TombstonesWritten counts the tombstones a delete wrote, which stay when
	// it stops or the bucket replicates.
	TombstonesWritten int `json:"tombstonesWritten,omitempty"`
}

// TablesCleanupEvent is one event of a cleanup. Exactly one field is set.
type TablesCleanupEvent struct {
	Candidate *TablesCleanupCandidate `json:"candidate,omitempty"`
	Skipped   *TablesCleanupSkipped   `json:"skipped,omitempty"`
	Stopped   *TablesCleanupStopped   `json:"stopped,omitempty"`
	Deleted   *TablesCleanupDeleted   `json:"deleted,omitempty"`
	Failed    *TablesCleanupFailed    `json:"failed,omitempty"`
	Progress  *TablesCleanupProgress  `json:"progress,omitempty"`
	Summary   *TablesCleanupSummary   `json:"summary,omitempty"`
	Error     string                  `json:"error,omitempty"`
}

// TablesCleanupOptions selects what a cleanup does.
type TablesCleanupOptions struct {
	// Prefixes are the prefixes to delete. When empty, the cleanup only lists
	// the unreferenced prefixes.
	Prefixes []string
	// Prefix limits a listing to the locations at, above or below it. The
	// server refuses it on a delete, which names its prefixes instead.
	Prefix string
	// MinAge skips a prefix written more recently. Zero uses the server
	// default of 24 hours; the server refuses less than an hour, including a
	// negative age.
	MinAge time.Duration
}

// tablesCleanupBusyCode is the error a delete gets while another cleanup or a
// table registration holds the warehouse.
const tablesCleanupBusyCode = "XMinioTablesCleanupBusy"

// errTablesCleanupTruncated ends a cleanup whose stream stopped before its
// summary, so a delete cut short is not taken for a finished one.
var errTablesCleanupTruncated = fmt.Errorf("tables cleanup stream ended before its summary: %w", io.ErrUnexpectedEOF)

// ErrTablesCleanupOutcomeUnknown wraps the error of a delete that may have run
// on the server: the request was sent, and AIStor's answer did not arrive in
// full, either because the answer did not prove it came from AIStor or
// because its stream ended before the summary. An error event in the stream
// also wraps it, as the delete may have removed prefixes before it.
// The delete is not sent again; listing the warehouse shows what is left, and
// naming those prefixes again finishes them.
var ErrTablesCleanupOutcomeUnknown = errors.New("tables cleanup: the delete may have run")

// retryTablesCleanup repeats a cleanup request as executeMethod does by
// default, except when the warehouse is busy: the lock can be held for as long
// as a delete takes, which outlasts the retries, so the caller decides.
func retryTablesCleanup(res *http.Response, body []byte, err error) bool {
	if err != nil {
		return true
	}
	var e ErrorResponse
	_ = json.Unmarshal(body, &e)
	if e.Code == tablesCleanupBusyCode {
		return false
	}
	return isAdminErrCodeRetryable(e.Code) || isHTTPStatusRetryable(res.StatusCode)
}

// tablesCleanupNotInitializedCode is the error AIStor answers with before it
// routes a request, while it starts.
const tablesCleanupNotInitializedCode = "XMinioServerNotInitialized"

// tablesCleanupDeleteRetry is the retry policy of a delete. AIStor changes
// nothing before its stream starts, so an error it answers with means the
// delete did not run. But a proxy between the client and AIStor can answer
// with any status and body after it forwarded the request, so an answer is
// taken as AIStor's only when tablesCleanupAIStorError proves it. AIStor's
// 4xx, or its busy answer, ends the call with that error, and AIStor still
// starting repeats the delete. Any other answer, and an attempt that was sent
// and got none, may have deleted prefixes, and repeating it would report only
// what the repeat found, so it ends the call with unknown set. A delete that
// was not sent is repeated.
type tablesCleanupDeleteRetry struct {
	unknown bool
}

// next has the signature of requestData.retry.
func (r *tablesCleanupDeleteRetry) next(res *http.Response, body []byte, err error) bool {
	if err != nil {
		var notSent *requestNotSentError
		if errors.As(err, &notSent) || filesNotSent(err) {
			return true
		}
		r.unknown = true
		return false
	}
	e, ok := tablesCleanupAIStorError(res, body)
	// AIStor sends both of its codes with 503.
	unavailable := res.StatusCode == http.StatusServiceUnavailable
	switch {
	case !ok:
		r.unknown = true
	case unavailable && e.Code == tablesCleanupNotInitializedCode:
		return true
	case unavailable && e.Code == tablesCleanupBusyCode:
	case res.StatusCode >= 400 && res.StatusCode < 500:
	default:
		r.unknown = true
	}
	return false
}

// tablesCleanupAIStorError decodes an error answer and reports whether AIStor
// wrote it: it carries a code and the request id of the X-Amz-Request-Id
// header, which AIStor sets on every request it routes, before any check can
// refuse it. A proxy that answers on its own does not put that id in its body.
func tablesCleanupAIStorError(res *http.Response, body []byte) (ErrorResponse, bool) {
	id := res.Header.Get("X-Amz-Request-Id")
	if id == "" {
		return ErrorResponse{}, false
	}
	var e ErrorResponse
	answer := &http.Response{Body: io.NopCloser(bytes.NewReader(body))}
	if err := decodeErrorResponse(answer, &e, &e); err != nil {
		return ErrorResponse{}, false
	}
	return e, e.Code != "" && e.RequestID == id
}

// TablesCleanup lists the prefixes of a warehouse bucket that no table,
// view, function, live table file or Delta Sharing share references, or,
// when opts names prefixes, deletes those of them the server still finds
// unreferenced. A delete cannot be undone. Events stream as the server
// produces them, ending with a summary; a failure after the first event
// arrives as an error, as does a stream that ends before its summary. A
// delete is sent again only when it is known not to have run; when it may
// have, the error wraps ErrTablesCleanupOutcomeUnknown.
// Stopping the iteration closes the connection, which stops a delete the
// server is running: the prefix it was deleting keeps its tombstone, the
// prefixes it had not reached are untouched, and naming any of them again
// finishes them.
func (adm *AdminClient) TablesCleanup(ctx context.Context, warehouse string, opts TablesCleanupOptions) iter.Seq2[TablesCleanupEvent, error] {
	return func(yield func(TablesCleanupEvent, error) bool) {
		values := make(url.Values)
		values.Set("warehouse", warehouse)
		var body []byte
		retry := retryTablesCleanup
		var deleteRetry *tablesCleanupDeleteRetry
		if len(opts.Prefixes) > 0 {
			deleteRetry = &tablesCleanupDeleteRetry{}
			retry = deleteRetry.next
			values.Set("confirm", "true")
			var err error
			body, err = json.Marshal(struct {
				Prefixes []string `json:"prefixes"`
			}{opts.Prefixes})
			if err != nil {
				yield(TablesCleanupEvent{}, err)
				return
			}
		} else {
			values.Set("dry-run", "true")
		}
		if opts.Prefix != "" {
			values.Set("prefix", opts.Prefix)
		}
		// Any nonzero age is sent, so the server refuses an invalid one
		// instead of a delete running with its default.
		if opts.MinAge != 0 {
			values.Set("min-age", opts.MinAge.String())
		}

		resp, err := adm.executeMethod(ctx, http.MethodPost, requestData{
			relPath:     adminAPIPrefix + "/tables/cleanup",
			queryValues: values,
			content:     body,
			retry:       retry,
		})
		// unknown reports whether the last attempt may have run a delete.
		unknown := deleteRetry != nil && deleteRetry.unknown
		if err != nil {
			if unknown {
				err = fmt.Errorf("%w: %w", ErrTablesCleanupOutcomeUnknown, err)
			}
			yield(TablesCleanupEvent{}, err)
			return
		}
		// Close without draining: a caller that stops early must not wait for
		// the rest of the cleanup. An error response is already in memory.
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			// AIStor answers a delete that runs with 200, so another success,
			// which executeMethod returns without asking the retry hook, came
			// from a proxy.
			if deleteRetry != nil && resp.StatusCode < http.StatusMultipleChoices {
				unknown = true
			}
			err := httpRespToErrorResponse(resp)
			if unknown {
				err = fmt.Errorf("%w: %w", ErrTablesCleanupOutcomeUnknown, err)
			}
			yield(TablesCleanupEvent{}, err)
			return
		}
		dec := json.NewDecoder(resp.Body)
		for {
			var e TablesCleanupEvent
			if err := dec.Decode(&e); err != nil {
				if errors.Is(err, io.EOF) {
					// The server ends every stream with a summary or an
					// error, so one without either was cut short.
					err = errTablesCleanupTruncated
				}
				if deleteRetry != nil {
					err = fmt.Errorf("%w: %w", ErrTablesCleanupOutcomeUnknown, err)
				}
				yield(TablesCleanupEvent{}, err)
				return
			}
			if e.Error != "" {
				err := errors.New(e.Error)
				if deleteRetry != nil {
					err = fmt.Errorf("%w: %w", ErrTablesCleanupOutcomeUnknown, err)
				}
				yield(TablesCleanupEvent{}, err)
				return
			}
			if !yield(e, nil) || e.Summary != nil {
				return
			}
		}
	}
}
