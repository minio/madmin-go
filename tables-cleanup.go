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

// TablesCleanup lists the prefixes of a warehouse bucket that no table,
// view, function, live table file or Delta Sharing share references, or,
// when opts names prefixes, deletes those of them the server still finds
// unreferenced. A delete cannot be undone. Events stream as the server
// produces them, ending with a summary; a failure after the first event
// arrives as an error, as does a stream that ends before its summary.
// Stopping the iteration closes the connection, which stops a delete the
// server is running: the prefix it was deleting keeps its tombstone, the
// prefixes it had not reached are untouched, and naming any of them again
// finishes them.
func (adm *AdminClient) TablesCleanup(ctx context.Context, warehouse string, opts TablesCleanupOptions) iter.Seq2[TablesCleanupEvent, error] {
	return func(yield func(TablesCleanupEvent, error) bool) {
		values := make(url.Values)
		values.Set("warehouse", warehouse)
		var body []byte
		if len(opts.Prefixes) > 0 {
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
			retry:       retryTablesCleanup,
		})
		if err != nil {
			yield(TablesCleanupEvent{}, err)
			return
		}
		// Close without draining: a caller that stops early must not wait for
		// the rest of the cleanup. An error response is already in memory.
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			yield(TablesCleanupEvent{}, httpRespToErrorResponse(resp))
			return
		}
		dec := json.NewDecoder(resp.Body)
		for {
			var e TablesCleanupEvent
			if err := dec.Decode(&e); err != nil {
				if errors.Is(err, io.EOF) {
					// The server ends every stream with a summary or an
					// error, so one without either was cut short.
					yield(TablesCleanupEvent{}, errTablesCleanupTruncated)
				} else {
					yield(TablesCleanupEvent{}, err)
				}
				return
			}
			if e.Error != "" {
				yield(TablesCleanupEvent{}, errors.New(e.Error))
				return
			}
			if !yield(e, nil) || e.Summary != nil {
				return
			}
		}
	}
}
