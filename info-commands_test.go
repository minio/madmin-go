//
// Copyright (c) 2015-2025 MinIO, Inc.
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

package madmin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"testing"
)

// TestListNotificationARNs tests the ListNotificationARNs method of the Services struct.
func TestListNotificationARNs(t *testing.T) {
	tests := []struct {
		name     string
		services Services
		expected []ARN
	}{
		{
			name:     "Empty Services",
			services: Services{},
			expected: []ARN{},
		},
		{
			name: "Nil Notifications",
			services: Services{
				Notifications: nil,
			},
			expected: []ARN{},
		},
		{
			name: "Single Notification",
			services: Services{
				Notifications: []map[string][]TargetIDStatus{
					{
						"queue1": []TargetIDStatus{
							{"target1": Status{Status: "active"}},
						},
					},
				},
			},
			expected: []ARN{
				{
					Type:     ServiceType("sqs"),
					ID:       "target1",
					Resource: "queue1",
					Region:   "",
					Bucket:   "",
				},
			},
		},
		{
			name: "Multiple Notifications",
			services: Services{
				Notifications: []map[string][]TargetIDStatus{
					{
						"queue1": []TargetIDStatus{
							{"target1": Status{Status: "active"}},
							{"target2": Status{Status: "inactive"}},
						},
						"queue2": []TargetIDStatus{
							{"target3": Status{Status: "active"}},
						},
					},
					{
						"queue3": []TargetIDStatus{
							{"target4": Status{Status: "inactive"}},
						},
					},
				},
			},
			expected: []ARN{
				{
					Type:     ServiceType("sqs"),
					ID:       "target1",
					Resource: "queue1",
					Region:   "",
					Bucket:   "",
				},
				{
					Type:     ServiceType("sqs"),
					ID:       "target2",
					Resource: "queue1",
					Region:   "",
					Bucket:   "",
				},
				{
					Type:     ServiceType("sqs"),
					ID:       "target3",
					Resource: "queue2",
					Region:   "",
					Bucket:   "",
				},
				{
					Type:     ServiceType("sqs"),
					ID:       "target4",
					Resource: "queue3",
					Region:   "",
					Bucket:   "",
				},
			},
		},
		{
			name: "Empty Target Types",
			services: Services{
				Notifications: []map[string][]TargetIDStatus{
					{},
				},
			},
			expected: []ARN{},
		},
		{
			name: "Empty Target Statuses",
			services: Services{
				Notifications: []map[string][]TargetIDStatus{
					{
						"queue1": []TargetIDStatus{},
					},
				},
			},
			expected: []ARN{},
		},
		{
			name: "Empty Target ID",
			services: Services{
				Notifications: []map[string][]TargetIDStatus{
					{
						"queue1": []TargetIDStatus{
							{"": Status{Status: "active"}},
						},
					},
				},
			},
			expected: []ARN{
				{
					Type:     ServiceType("sqs"),
					ID:       "",
					Resource: "queue1",
					Region:   "",
					Bucket:   "",
				},
			},
		},
		{
			name: "Multiple Target IDs in Single Status",
			services: Services{
				Notifications: []map[string][]TargetIDStatus{
					{
						"queue1": []TargetIDStatus{
							{
								"target1": Status{Status: "active"},
								"target2": Status{Status: "inactive"},
							},
						},
					},
				},
			},
			expected: []ARN{
				{
					Type:     ServiceType("sqs"),
					ID:       "target1",
					Resource: "queue1",
					Region:   "",
					Bucket:   "",
				},
				{
					Type:     ServiceType("sqs"),
					ID:       "target2",
					Resource: "queue1",
					Region:   "",
					Bucket:   "",
				},
			},
		},
		{
			name: "Invalid TargetIDStatus",
			services: Services{
				Notifications: []map[string][]TargetIDStatus{
					{
						"queue1": []TargetIDStatus{
							{}, // Empty TargetIDStatus map
						},
					},
				},
			},
			expected: []ARN{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.services.ListNotificationARNs()
			// Sort ARNs by ID for consistent comparison
			sort.Slice(got, func(i, j int) bool {
				return got[i].ID < got[j].ID
			})
			sort.Slice(tt.expected, func(i, j int) bool {
				return tt.expected[i].ID < tt.expected[j].ID
			})

			if len(got) != len(tt.expected) {
				t.Errorf("ListNotificationARNs() length = %d, want %d; got = %v, want = %v", len(got), len(tt.expected), got, tt.expected)
				return
			}

			for i := range got {
				if ok, diff := compareARNs(got[i], tt.expected[i]); !ok {
					t.Errorf("ListNotificationARNs() ARN[%d] mismatch: %s; got = %+v, want = %+v", i, diff, got[i], tt.expected[i])
				}
			}
		})
	}
}

// compareARNs compares two ARN structs and returns true if they are equal, along with a diff string if unequal.
func compareARNs(a, b ARN) (bool, string) {
	if a.Type != b.Type {
		return false, fmt.Sprintf("Type mismatch: %q != %q", a.Type, b.Type)
	}
	if a.ID != b.ID {
		return false, fmt.Sprintf("ID mismatch: %q != %q", a.ID, b.ID)
	}
	if a.Region != b.Region {
		return false, fmt.Sprintf("Region mismatch: %q != %q", a.Region, b.Region)
	}
	if a.Resource != b.Resource {
		return false, fmt.Sprintf("Resource mismatch: %q != %q", a.Resource, b.Resource)
	}
	if a.Bucket != b.Bucket {
		return false, fmt.Sprintf("Bucket mismatch: %q != %q", a.Bucket, b.Bucket)
	}
	return true, ""
}

// TestInfoMessageWarnings checks the JSON and msgp encoding of InfoMessage.Warnings.
func TestInfoMessageWarnings(t *testing.T) {
	want := []string{"a", "b"}

	t.Run("json marshal emits warnings", func(t *testing.T) {
		b, err := json.Marshal(InfoMessage{Warnings: want})
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(b, &fields); err != nil {
			t.Fatal(err)
		}
		if got := string(fields["warnings"]); got != `["a","b"]` {
			t.Errorf(`top-level "warnings" = %s, want ["a","b"]; document = %s`, got, b)
		}

		var back InfoMessage
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(back.Warnings, want) {
			t.Errorf("json round trip Warnings = %q, want %q", back.Warnings, want)
		}
	})

	t.Run("json marshal omits empty warnings", func(t *testing.T) {
		for _, in := range []InfoMessage{{}, {Warnings: []string{}}} {
			b, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(b, &fields); err != nil {
				t.Fatal(err)
			}
			if _, ok := fields["warnings"]; ok {
				t.Errorf(`top-level "warnings" present in %s, want omitted`, b)
			}
		}
	})

	t.Run("json decode without warnings key", func(t *testing.T) {
		var info InfoMessage
		if err := json.Unmarshal([]byte(`{"mode":"online","deploymentID":"x"}`), &info); err != nil {
			t.Fatal(err)
		}
		if info.Warnings != nil {
			t.Errorf("Warnings = %q, want nil", info.Warnings)
		}
	})

	t.Run("msgp round trip", func(t *testing.T) {
		in := InfoMessage{Warnings: want}
		bts, err := in.MarshalMsg(nil)
		if err != nil {
			t.Fatal(err)
		}
		var out InfoMessage
		left, err := out.UnmarshalMsg(bts)
		if err != nil {
			t.Fatal(err)
		}
		if len(left) > 0 {
			t.Errorf("%d bytes left over after UnmarshalMsg()", len(left))
		}
		if !slices.Equal(out.Warnings, want) {
			t.Errorf("msgp round trip Warnings = %q, want %q", out.Warnings, want)
		}
	})

	t.Run("msgp marshal omits empty warnings", func(t *testing.T) {
		in := InfoMessage{}
		bts, err := in.MarshalMsg(nil)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(bts, []byte("warnings")) {
			t.Errorf(`msgp payload %q contains "warnings", want omitted`, bts)
		}
	})

	t.Run("msgp decode without warnings key clears warnings", func(t *testing.T) {
		in := InfoMessage{}
		bts, err := in.MarshalMsg(nil)
		if err != nil {
			t.Fatal(err)
		}
		out := InfoMessage{Warnings: []string{"stale"}}
		if _, err := out.UnmarshalMsg(bts); err != nil {
			t.Fatal(err)
		}
		if out.Warnings != nil {
			t.Errorf("Warnings = %q, want nil", out.Warnings)
		}
	})
}
