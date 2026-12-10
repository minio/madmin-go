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
//

package madmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"runtime"
	"testing"
	"time"
)

// TestCPUFreqStatsJSONMarshal tests that only Name and Governor are included in JSON output when set
func TestCPUFreqStatsJSONMarshal(t *testing.T) {
	tests := []struct {
		name     string
		input    CPUFreqStats
		expected string
	}{
		{
			name: "Only Name and Governor set",
			input: CPUFreqStats{
				Name:     "cpu0",
				Governor: "performance",
			},
			expected: `{"Name":"cpu0","Governor":"performance"}`,
		},
		{
			name: "Only Name set",
			input: CPUFreqStats{
				Name: "cpu0",
			},
			expected: `{"Name":"cpu0"}`,
		},
		{
			name: "Only Governor set",
			input: CPUFreqStats{
				Governor: "powersave",
			},
			expected: `{"Governor":"powersave"}`,
		},
		{
			name:     "Empty struct",
			input:    CPUFreqStats{},
			expected: `{}`,
		},
		{
			name: "All fields set",
			input: CPUFreqStats{
				Name:                     "cpu0",
				Governor:                 "performance",
				CpuinfoCurrentFrequency:  ptr(uint64(2000000)),
				CpuinfoMinimumFrequency:  ptr(uint64(800000)),
				CpuinfoMaximumFrequency:  ptr(uint64(3000000)),
				CpuinfoTransitionLatency: ptr(uint64(1000)),
				ScalingCurrentFrequency:  ptr(uint64(2000000)),
				ScalingMinimumFrequency:  ptr(uint64(800000)),
				ScalingMaximumFrequency:  ptr(uint64(3000000)),
				AvailableGovernors:       "performance powersave",
				Driver:                   "intel_pstate",
				RelatedCpus:              "0-3",
				SetSpeed:                 "2000000",
			},
			expected: `{"Name":"cpu0","Governor":"performance","CpuinfoCurrentFrequency":2000000,"CpuinfoMinimumFrequency":800000,"CpuinfoMaximumFrequency":3000000,"CpuinfoTransitionLatency":1000,"ScalingCurrentFrequency":2000000,"ScalingMinimumFrequency":800000,"ScalingMaximumFrequency":3000000,"AvailableGovernors":"performance powersave","Driver":"intel_pstate","RelatedCpus":"0-3","SetSpeed":"2000000"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output, err := json.Marshal(tt.input)
			if err != nil {
				t.Fatalf("Failed to marshal JSON: %v", err)
			}

			if string(output) != tt.expected {
				t.Errorf("Expected JSON: %s, got: %s", tt.expected, string(output))
			}

			// Unmarshal back to verify structure
			var result CPUFreqStats
			if err := json.Unmarshal(output, &result); err != nil {
				t.Fatalf("Failed to unmarshal JSON: %v", err)
			}

			// Compare non-omitted fields
			if tt.input.Name != result.Name {
				t.Errorf("Expected Name: %s, got: %s", tt.input.Name, result.Name)
			}
			if tt.input.Governor != result.Governor {
				t.Errorf("Expected Governor: %s, got: %s", tt.input.Governor, result.Governor)
			}

			// Verify that unset fields remain unset after unmarshaling
			if tt.input.CpuinfoCurrentFrequency == nil && result.CpuinfoCurrentFrequency != nil {
				t.Errorf("Expected CpuinfoCurrentFrequency to be nil, got: %v", result.CpuinfoCurrentFrequency)
			}
			if tt.input.CpuinfoMinimumFrequency == nil && result.CpuinfoMinimumFrequency != nil {
				t.Errorf("Expected CpuinfoMinimumFrequency to be nil, got: %v", result.CpuinfoMinimumFrequency)
			}
			if tt.input.CpuinfoMaximumFrequency == nil && result.CpuinfoMaximumFrequency != nil {
				t.Errorf("Expected CpuinfoMaximumFrequency to be nil, got: %v", result.CpuinfoMaximumFrequency)
			}
			if tt.input.CpuinfoTransitionLatency == nil && result.CpuinfoTransitionLatency != nil {
				t.Errorf("Expected CpuinfoTransitionLatency to be nil, got: %v", result.CpuinfoTransitionLatency)
			}
			if tt.input.ScalingCurrentFrequency == nil && result.ScalingCurrentFrequency != nil {
				t.Errorf("Expected ScalingCurrentFrequency to be nil, got: %v", result.ScalingCurrentFrequency)
			}
			if tt.input.ScalingMinimumFrequency == nil && result.ScalingMinimumFrequency != nil {
				t.Errorf("Expected ScalingMinimumFrequency to be nil, got: %v", result.ScalingMinimumFrequency)
			}
			if tt.input.ScalingMaximumFrequency == nil && result.ScalingMaximumFrequency != nil {
				t.Errorf("Expected ScalingMaximumFrequency to be nil, got: %v", result.ScalingMaximumFrequency)
			}
			if tt.input.AvailableGovernors == "" && result.AvailableGovernors != "" {
				t.Errorf("Expected AvailableGovernors to be empty, got: %s", result.AvailableGovernors)
			}
			if tt.input.Driver == "" && result.Driver != "" {
				t.Errorf("Expected Driver to be empty, got: %s", result.Driver)
			}
			if tt.input.RelatedCpus == "" && result.RelatedCpus != "" {
				t.Errorf("Expected RelatedCpus to be empty, got: %s", result.RelatedCpus)
			}
			if tt.input.SetSpeed == "" && result.SetSpeed != "" {
				t.Errorf("Expected SetSpeed to be empty, got: %s", result.SetSpeed)
			}
		})
	}
}

// ptr is a helper function to create a pointer to a uint64
func ptr(val uint64) *uint64 {
	return &val
}

// TestProductInfoJSONMarshal tests that empty DMI fields are dropped from
// the JSON output via the omitempty tags.
func TestProductInfoJSONMarshal(t *testing.T) {
	tests := []struct {
		name     string
		input    ProductInfo
		expected string
	}{
		{
			name: "Only addr set (no DMI — macOS / non-root / container)",
			input: ProductInfo{
				NodeCommon: NodeCommon{Addr: "node-1:9000"},
			},
			expected: `{"addr":"node-1:9000"}`,
		},
		{
			name: "Fully populated (Linux + root)",
			input: ProductInfo{
				NodeCommon:   NodeCommon{Addr: "node-1:9000"},
				Family:       "PowerEdge",
				Name:         "PowerEdge R750",
				Vendor:       "Dell Inc.",
				SerialNumber: "5XYZ123",
				UUID:         "4c4c4544-0058-5910-8050-cac04f445232",
				SKU:          "SKU=PE-R750",
				Version:      "2.10.0",
			},
			expected: `{"addr":"node-1:9000","family":"PowerEdge","name":"PowerEdge R750","vendor":"Dell Inc.","serial_number":"5XYZ123","uuid":"4c4c4544-0058-5910-8050-cac04f445232","sku":"SKU=PE-R750","version":"2.10.0"}`,
		},
		{
			name: "Partial (non-root Linux: serial/uuid restricted)",
			input: ProductInfo{
				NodeCommon: NodeCommon{Addr: "node-1:9000"},
				Family:     "PowerEdge",
				Name:       "PowerEdge R750",
				Vendor:     "Dell Inc.",
				SKU:        "SKU=PE-R750",
				Version:    "2.10.0",
			},
			expected: `{"addr":"node-1:9000","family":"PowerEdge","name":"PowerEdge R750","vendor":"Dell Inc.","sku":"SKU=PE-R750","version":"2.10.0"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output, err := json.Marshal(tt.input)
			if err != nil {
				t.Fatalf("Failed to marshal JSON: %v", err)
			}
			if string(output) != tt.expected {
				t.Errorf("Expected JSON: %s, got: %s", tt.expected, string(output))
			}
		})
	}
}

// TestCPUMultithreadingDetection tests actual CPU detection on the running system
func TestCPUMultithreadingDetection(t *testing.T) {
	cpusInfo := GetCPUs(context.TODO(), "test-addr")

	if len(cpusInfo.CPUs) == 0 {
		t.Fatal("Expected at least one CPU entry")
	}

	for i, cpu := range cpusInfo.CPUs {
		t.Logf("CPU %d:", i)
		t.Logf("  ModelName: %s", cpu.ModelName)
		t.Logf("  Cores: %d", cpu.Cores)
		if cpu.MultithreadCapable != nil {
			t.Logf("  MultithreadCapable: %v", *cpu.MultithreadCapable)
		} else {
			t.Logf("  MultithreadCapable: <not available>")
		}
		if cpu.MultithreadEnabled != nil {
			t.Logf("  MultithreadEnabled: %v", *cpu.MultithreadEnabled)
		} else {
			t.Logf("  MultithreadEnabled: <not available>")
		}

		if cpu.Cores == 0 {
			t.Errorf("CPU %d: Expected Cores to be greater than 0", i)
		}

		if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
			if cpu.MultithreadCapable == nil {
				t.Errorf("CPU %d: MultithreadCapable should be set on Linux/Darwin platforms", i)
			}
			if cpu.MultithreadEnabled == nil {
				t.Errorf("CPU %d: MultithreadEnabled should be set on Linux/Darwin platforms", i)
			}
			if cpu.MultithreadEnabled != nil && cpu.MultithreadCapable != nil {
				if *cpu.MultithreadEnabled && !*cpu.MultithreadCapable {
					t.Errorf("CPU %d: MultithreadEnabled is true but MultithreadCapable is false (impossible)", i)
				}
			}
		} else {
			if cpu.MultithreadCapable != nil {
				t.Errorf("CPU %d: MultithreadCapable should be nil on unsupported platforms", i)
			}
			if cpu.MultithreadEnabled != nil {
				t.Errorf("CPU %d: MultithreadEnabled should be nil on unsupported platforms", i)
			}
		}
	}

	if len(cpusInfo.CPUs) > 1 {
		first := cpusInfo.CPUs[0]
		for i := 1; i < len(cpusInfo.CPUs); i++ {
			if (cpusInfo.CPUs[i].MultithreadCapable == nil) != (first.MultithreadCapable == nil) {
				t.Errorf("CPU %d has different MultithreadCapable presence than CPU 0", i)
			}
			if cpusInfo.CPUs[i].MultithreadCapable != nil && first.MultithreadCapable != nil {
				if *cpusInfo.CPUs[i].MultithreadCapable != *first.MultithreadCapable {
					t.Errorf("CPU %d has different MultithreadCapable value than CPU 0", i)
				}
			}
			if (cpusInfo.CPUs[i].MultithreadEnabled == nil) != (first.MultithreadEnabled == nil) {
				t.Errorf("CPU %d has different MultithreadEnabled presence than CPU 0", i)
			}
			if cpusInfo.CPUs[i].MultithreadEnabled != nil && first.MultithreadEnabled != nil {
				if *cpusInfo.CPUs[i].MultithreadEnabled != *first.MultithreadEnabled {
					t.Errorf("CPU %d has different MultithreadEnabled value than CPU 0", i)
				}
			}
		}
	}
}

// TestServerHealthInfoPreservesBufferedFrames verifies the version probe does
// not swallow the frames behind it. The probe's decoder reads ahead, so when
// the server emits several frames into one flush the bytes after the version
// frame land in that decoder's buffer. Callers decode the rest of the stream
// from resp.Body with a decoder of their own, and would otherwise pick up a
// frame whose prefix is already gone.
func TestServerHealthInfoPreservesBufferedFrames(t *testing.T) {
	frame := func(ts time.Time) []byte {
		b, err := json.Marshal(HealthInfo{Version: HealthInfoVersion, TimeStamp: ts})
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		return b
	}
	first, second := time.Unix(500, 0).UTC(), time.Unix(1000, 0).UTC()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		// Both frames in a single write, so they reach the client in one read.
		_, _ = w.Write(append(frame(first), frame(second)...))
	}))
	defer server.Close()

	client, err := New(mustParseHost(t, server.URL), "ak", "sk", false)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	resp, version, err := client.ServerHealthInfo(context.Background(),
		[]HealthDataType{HealthDataTypeMinioInfo}, time.Second, "")
	if err != nil {
		t.Fatalf("ServerHealthInfo: %v", err)
	}
	defer resp.Body.Close()

	if version != HealthInfoVersion {
		t.Errorf("version = %q, want %q", version, HealthInfoVersion)
	}

	var got HealthInfo
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decoding the frame after the version probe: %v", err)
	}
	if !got.TimeStamp.Equal(second) {
		t.Errorf("TimeStamp = %v, want the frame after the probe (%v)", got.TimeStamp, second)
	}
}

func TestIAMPolicyDiagJSON(t *testing.T) {
	testCases := []struct {
		name string
		diag IAMPolicyDiag
		want string
	}{
		{name: "conflict", diag: IAMPolicyDiag{SystemNameConflict: true}, want: `{"system_name_conflict":true}`},
		{name: "no-findings", diag: IAMPolicyDiag{}, want: `{}`},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			buf, err := json.Marshal(tc.diag)
			if err != nil {
				t.Fatal(err)
			}
			if string(buf) != tc.want {
				t.Fatalf("want %s, got %s", tc.want, buf)
			}
			var got IAMPolicyDiag
			if err := json.Unmarshal(buf, &got); err != nil {
				t.Fatal(err)
			}
			if got.SystemNameConflict != tc.diag.SystemNameConflict {
				t.Fatalf("round trip: want %v, got %v", tc.diag.SystemNameConflict, got.SystemNameConflict)
			}
		})
	}
}

func TestTablesHealthInfoJSON(t *testing.T) {
	want := HealthInfo{Version: HealthInfoVersion, Minio: MinioHealthInfo{Tables: &TablesHealthInfo{
		Warehouses: 2,
		Namespaces: 3,
		Tables:     5,
		Maintenance: map[string]TableMaintenanceNode{
			"compaction": {
				Runs:   TableMaintenanceRuns{InFlight: 1, Done: TimedAction{Count: 4, AccTime: 9, MinTime: 1, MaxTime: 5}, DurationBuckets: map[string]uint64{"1": 4, "+Inf": 4}},
				Groups: TableMaintenanceGroups{InFlight: 2},
				Memory: TableMaintenanceMemory{PeakArrowBytes: 1 << 20, NodePeakArrowBytes: 2 << 20},
				IO:     TableMaintenanceIO{BytesRead: 10, BytesWritten: 20, Ops: TableMaintenanceIOOps{Get: 3}, ThrottleSecs: 1.5},
			},
		},
		Work: map[string]map[string]uint64{"compaction": {"files_rewritten": 8, "commit_races_lost": 1}},
		Compaction: &TableCompactionClusterBacklog{
			Complete:             true,
			Components:           map[string]TableCompactionClusterBacklogComponent{"small_files": {Files: 12}, "delete_files": {Files: 4}},
			TablesOverdue:        2,
			OldestOverdueSecs:    7200,
			TablesOverdueBuckets: map[string]int64{"3600": 1, "+Inf": 2},
		},
		Jobs: map[string]TablesMaintenanceJobHealth{
			"compaction": {Cycles: 7, LastCycleSecs: 42.5, LastRun: time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)},
			"record_expiration": {Cycles: 3, LastCycleSecs: 1.5, Overdue: &TableMaintenanceOverdue{
				Tables: 1, OldestSecs: 600, Buckets: map[string]int64{"3600": 1, "+Inf": 1},
			}},
		},
		Config: &TablesMaintenanceConfig{
			Jobs:                 map[string]TablesMaintenanceJobConfig{"compaction": {Enabled: true, IntervalSecs: 3600}, "snapshot_expiration": {}},
			PollIntervalSecs:     300,
			ThrottleFactor:       2,
			ThrottleMaxSleepSecs: 1,
		},
		Sizes: &TablesSizeTotals{DataBytes: 1000, DeleteBytes: 100, DeleteFiles: 10, MetadataBytes: 50, MeasuredTables: 2, UnmeasuredTables: 1},
	}}}
	buf, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got HealthInfo
	if err := json.Unmarshal(buf, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Minio.Tables, want.Minio.Tables) {
		t.Errorf("round trip:\n got %+v\nwant %+v", got.Minio.Tables, want.Minio.Tables)
	}

	const golden = `{
		"warehouses":2,"namespaces":3,"tables":5,
		"maintenance":{"compaction":{
			"runs":{"inflight":1,"done":{"count":4,"acc_time_ns":9,"min_ns":1,"max_ns":5},"duration_buckets":{"1":4,"+Inf":4}},
			"groups":{"inflight":2},
			"memory":{"peak_arrow_bytes":1048576,"node_peak_arrow_bytes":2097152},
			"io":{"bytes_read":10,"bytes_written":20,"ops":{"get":3},"throttle_secs":1.5}}},
		"work":{"compaction":{"files_rewritten":8,"commit_races_lost":1}},
		"compaction":{"complete":true,
			"components":{"small_files":{"files":12},"delete_files":{"files":4}},
			"tables_overdue":2,"oldest_overdue_secs":7200,
			"tables_overdue_buckets":{"3600":1,"+Inf":2}},
		"jobs":{"compaction":{"cycles":7,"last_cycle_secs":42.5,"last_run":"2026-11-24T10:00:00Z"},
			"record_expiration":{"cycles":3,"last_cycle_secs":1.5,
				"overdue":{"tables":1,"oldest_secs":600,"buckets":{"3600":1,"+Inf":1}}}},
		"config":{"jobs":{"compaction":{"enabled":true,"interval_secs":3600},"snapshot_expiration":{"enabled":false}},
			"poll_interval_secs":300,"throttle_factor":2,"throttle_max_sleep_secs":1},
		"sizes":{"data_bytes":1000,"delete_bytes":100,"delete_files":10,"metadata_bytes":50,
			"measured_tables":2,"unmeasured_tables":1}}`
	var emitted map[string]any
	if err := json.Unmarshal(buf, &emitted); err != nil {
		t.Fatal(err)
	}
	var wantWire any
	if err := json.Unmarshal([]byte(golden), &wantWire); err != nil {
		t.Fatal(err)
	}
	minio, _ := emitted["minio"].(map[string]any)
	if gotWire := minio["tables"]; !reflect.DeepEqual(gotWire, wantWire) {
		t.Errorf("emitted wire names:\n got %v\nwant %v", gotWire, wantWire)
	}

	var decoded HealthInfo
	if err := json.Unmarshal([]byte(`{"version":"`+HealthInfoVersion+`","minio":{"tables":`+golden+`}}`), &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded.Minio.Tables, want.Minio.Tables) {
		t.Errorf("decode golden:\n got %+v\nwant %+v", decoded.Minio.Tables, want.Minio.Tables)
	}

	var old HealthInfo
	if err := json.Unmarshal([]byte(`{"version":"3","minio":{"iam_info":{"total_policies":1}}}`), &old); err != nil {
		t.Fatalf("payload without tables: %v", err)
	}
	if old.Minio.Tables != nil || old.Minio.IAMInfo == nil || old.Minio.IAMInfo.TotalPolicies != 1 {
		t.Errorf("payload without tables decoded to Tables=%+v IAMInfo=%+v", old.Minio.Tables, old.Minio.IAMInfo)
	}
}

// Call-home requests every type in HealthDataTypesList, so a type missing from
// it is never uploaded.
func TestHealthDataTypesListComplete(t *testing.T) {
	listed := make(map[HealthDataType]bool, len(HealthDataTypesList))
	for _, typ := range HealthDataTypesList {
		listed[typ] = true
	}
	for name, typ := range HealthDataTypesMap {
		if !listed[typ] {
			t.Errorf("%s missing from HealthDataTypesList", name)
		}
	}
	if len(listed) != len(HealthDataTypesMap) || !listed[HealthDataTypeTables] {
		t.Errorf("HealthDataTypesList = %v, want exactly the types of HealthDataTypesMap, tables included", HealthDataTypesList)
	}
	if HealthDataTypesMap["tables"] != HealthDataTypeTables || HealthDataTypeTables != "tables" {
		t.Errorf(`"tables" must map to HealthDataTypeTables and be its query name`)
	}
}

func TestPartitionSMARTJSON(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		buf, err := json.Marshal(Partition{Device: "/dev/nvme0n1", Mountpoint: "/mnt/drive1"})
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(buf, []byte(`"drive_smart"`)) || bytes.Contains(buf, []byte(`"smart"`)) {
			t.Fatalf("partition without SMART must not carry the keys, got %s", buf)
		}
	})

	t.Run("older payload", func(t *testing.T) {
		var got Partition
		if err := json.Unmarshal([]byte(`{"device":"/dev/sdb","major":8,"minor":16,"mountpoint":"/mnt/drive1"}`), &got); err != nil {
			t.Fatal(err)
		}
		if got.DriveSMART != nil || got.SMART != nil {
			t.Fatalf("want no SMART, got %+v %+v", got.DriveSMART, got.SMART)
		}
	})

	t.Run("v4.11.0 payload", func(t *testing.T) {
		var got Partition
		if err := json.Unmarshal([]byte(`{"mountpoint":"/mnt/drive1","smart":{"n":1,"temperature":41,"nvme":{"n":1,"warningTempThreshold":75}}}`), &got); err != nil {
			t.Fatal(err)
		}
		if got.SMART == nil || got.SMART.Temperature != 41 || got.SMART.NVMe == nil || got.SMART.NVMe.WarningTempThreshold != 75 {
			t.Fatalf("want the released smart key in SMART, got %+v", got.SMART)
		}
		if got.DriveSMART != nil {
			t.Fatalf("want nil DriveSMART, got %+v", got.DriveSMART)
		}
	})

	t.Run("round trip", func(t *testing.T) {
		want := Partition{
			Device:     "/dev/nvme5n1",
			Major:      259,
			Minor:      7,
			Mountpoint: "/mnt/drive6",
			DriveSMART: &DriveSMART{
				Temperature:  86,
				PowerOnHours: 26280,
				NVMe: &DriveSMARTNVMe{
					WarningTempTime:       31540,
					CritCompTime:          95,
					ThermalManagementTime: 120,
					WarningTempThreshold:  75,
					CriticalTempThreshold: 85,
					HottestSensorTemp:     91,
				},
			},
		}
		buf, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(buf, []byte(`"drive_smart":{`)) {
			t.Fatalf("partition must carry its SMART data under \"drive_smart\", got %s", buf)
		}
		var got Partition
		if err := json.Unmarshal(buf, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round trip:\nwant %+v\ngot  %+v", want.DriveSMART.NVMe, got.DriveSMART.NVMe)
		}
	})

	t.Run("wire format", func(t *testing.T) {
		// Exact JSON, so a renamed key fails here: values a drive reported keep
		// their names, and temperatures, limits and power-on hours it did not
		// report are absent, never 0. The NVMe time counters are always sent.
		testCases := []struct {
			name  string
			smart DriveSMART
			want  string
		}{
			{
				name: "nvme",
				smart: DriveSMART{
					Temperature:  86,
					PowerOnHours: 26280,
					NVMe: &DriveSMARTNVMe{
						WarningTempTime:       31540,
						CritCompTime:          95,
						ThermalManagementTime: 120,
						WarningTempThreshold:  75,
						CriticalTempThreshold: 85,
						HottestSensorTemp:     91,
					},
				},
				want: `{"temperature":86,"power_on_hours":26280,"nvme":{"warning_temp_time":31540,"crit_comp_time":95,` +
					`"thermal_management_time":120,"warning_temp_threshold":75,"critical_temp_threshold":85,"hottest_sensor_temp":91}}`,
			},
			{
				name:  "nvme without temperatures",
				smart: DriveSMART{PowerOnHours: 10, NVMe: &DriveSMARTNVMe{WarningTempTime: 5}},
				want:  `{"power_on_hours":10,"nvme":{"warning_temp_time":5,"crit_comp_time":0,"thermal_management_time":0}}`,
			},
			{
				name:  "sata",
				smart: DriveSMART{Temperature: 41, PowerOnHours: 1200},
				want:  `{"temperature":41,"power_on_hours":1200}`,
			},
		}
		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				buf, err := json.Marshal(tc.smart)
				if err != nil {
					t.Fatal(err)
				}
				if string(buf) != tc.want {
					t.Fatalf("want %s\ngot  %s", tc.want, buf)
				}
			})
		}
	})
}

func TestPartitionsSMARTSummaryJSON(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		buf, err := json.Marshal(Partitions{NodeCommon: NodeCommon{Addr: "node1:9000"}})
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(buf, []byte(`"smart_summary"`)) {
			t.Fatalf("a node without SMART data must not carry the key, got %s", buf)
		}
	})

	t.Run("wire format", func(t *testing.T) {
		parts := Partitions{
			NodeCommon:   NodeCommon{Addr: "node1:9000"},
			Partitions:   []Partition{{Mountpoint: "/mnt/drive1", DriveSMART: &DriveSMART{Temperature: 74}}},
			SMARTSummary: &DriveSMARTSummary{Drives: 30, MaxTemperature: 74},
		}
		buf, err := json.Marshal(parts)
		if err != nil {
			t.Fatal(err)
		}
		want := `{"addr":"node1:9000","partitions":[{"major":0,"minor":0,"mountpoint":"/mnt/drive1","drive_smart":{"temperature":74}}],` +
			`"smart_summary":{"drives":30,"max_temperature":74}}`
		if string(buf) != want {
			t.Fatalf("want %s\ngot  %s", want, buf)
		}

		var got Partitions
		if err := json.Unmarshal(buf, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, parts) {
			t.Fatalf("round trip:\nwant %+v\ngot  %+v", parts, got)
		}
	})
}

// healthStreams returns the frames a server sends for one report in both
// formats, built the way the server builds them: the cumulative frame k is
// the whole report after section k, and the delta frame k carries only the
// key path that section k set. Frame 0 is the same in both.
func healthStreams(t *testing.T) (cumulative, delta [][]byte, final HealthInfo) {
	t.Helper()
	ts := time.Unix(1700000000, 0).UTC()
	info := HealthInfo{
		Version:   HealthInfoVersion,
		TimeStamp: ts,
		Minio:     MinioHealthInfo{Info: MinioInfo{DeploymentID: "deployment-1"}},
	}
	mustMarshal := func(v any) []byte {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		return b
	}
	sys := func(key string, v any) map[string]any {
		return map[string]any{"sys": map[string]any{key: v}}
	}
	minio := func(key string, v any) map[string]any {
		return map[string]any{"minio": map[string]any{key: v}}
	}
	cumulative = append(cumulative, mustMarshal(info))
	delta = append(delta, mustMarshal(info))
	steps := []func() any{
		func() any {
			info.Sys.CPUInfo = []CPUs{{NodeCommon: NodeCommon{Addr: "node-1"}}, {NodeCommon: NodeCommon{Addr: "node-2"}}}
			return sys("cpus", info.Sys.CPUInfo)
		},
		func() any {
			info.Sys.Partitions = []Partitions{{
				NodeCommon: NodeCommon{Addr: "node-1"},
				Partitions: []Partition{{Device: "/dev/nvme0n1", Major: 259}},
			}}
			return sys("partitions", info.Sys.Partitions)
		},
		// A section collected in two steps, local node then peers, is
		// sent twice; the second frame replaces the first array.
		func() any {
			info.Sys.SysErrs = []SysErrors{{NodeCommon: NodeCommon{Addr: "node-1"}}}
			return sys("errors", info.Sys.SysErrs)
		},
		func() any {
			info.Sys.SysErrs = append(info.Sys.SysErrs, SysErrors{NodeCommon: NodeCommon{Addr: "node-2"}, Errors: []string{"xfs"}})
			return sys("errors", info.Sys.SysErrs)
		},
		func() any {
			info.Minio.Config = MinioConfig{Config: map[string]any{"api": map[string]any{"requests_max": "0"}}}
			return minio("config", info.Minio.Config)
		},
		func() any {
			info.Minio.IAMInfo = &IAMInfo{TotalPolicies: 7}
			return minio("iam_info", info.Minio.IAMInfo)
		},
		func() any {
			info.Minio.Info = MinioInfo{
				Mode:         "online",
				DeploymentID: "deployment-1",
				Servers:      []ServerInfo{{Endpoint: "node-1:9000", Drives: []Disk{{Endpoint: "/data1"}}}},
			}
			return minio("info", info.Minio.Info)
		},
	}
	for _, step := range steps {
		delta = append(delta, mustMarshal(step()))
		cumulative = append(cumulative, mustMarshal(info))
	}
	return cumulative, delta, info
}

// streamHealthFrames serves frames as the healthinfo handler does: each
// frame a JSON line, flushed, with whitespace keepalives in between.
func streamHealthFrames(frames [][]byte, onRequest func(*http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if onRequest != nil {
			onRequest(r)
		}
		w.WriteHeader(http.StatusOK)
		for _, f := range frames {
			_, _ = w.Write(append(f, '\n'))
			_, _ = w.Write([]byte(" "))
			w.(http.Flusher).Flush()
		}
	}
}

func newHealthTestClient(t *testing.T, h http.Handler) *AdminClient {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	client, err := New(mustParseHost(t, server.URL), "ak", "sk", false)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return client
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	return string(b)
}

func TestCollectHealthInfoMergesBothFrameFormats(t *testing.T) {
	cumulative, delta, final := healthStreams(t)
	want := mustJSON(t, final)

	for name, frames := range map[string][][]byte{"cumulative": cumulative, "delta": delta} {
		t.Run(name, func(t *testing.T) {
			client := newHealthTestClient(t, streamHealthFrames(frames, nil))
			var seen []string
			got, err := client.CollectHealthInfo(context.Background(), HealthInfoOpts{}, func(hi HealthInfo) {
				seen = append(seen, mustJSON(t, hi))
			})
			if err != nil {
				t.Fatalf("CollectHealthInfo: %v", err)
			}
			if g := mustJSON(t, got); g != want {
				t.Fatalf("merged report differs\nwant %s\ngot  %s", want, g)
			}
			if got.Version != HealthInfoVersion || !got.TimeStamp.Equal(final.TimeStamp) {
				t.Fatalf("frame 0 header lost: version %q, timestamp %v", got.Version, got.TimeStamp)
			}
			// After frame k the caller holds exactly the report the
			// cumulative frame k carries.
			if len(seen) != len(cumulative) {
				t.Fatalf("onFrame called %d times, want %d", len(seen), len(cumulative))
			}
			for k := range cumulative {
				var snap HealthInfo
				if err := json.Unmarshal(cumulative[k], &snap); err != nil {
					t.Fatal(err)
				}
				if w := mustJSON(t, snap); seen[k] != w {
					t.Fatalf("report after frame %d\nwant %s\ngot  %s", k, w, seen[k])
				}
			}
		})
	}
}

func TestCollectHealthInfoQuery(t *testing.T) {
	var collect, legacy url.Values
	types := []HealthDataType{HealthDataTypeSysCPU, HealthDataTypeMinioInfo}

	client := newHealthTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get(HealthInfoFramesParam) != "" {
			collect = r.URL.Query()
		} else {
			legacy = r.URL.Query()
		}
		streamHealthFrames([][]byte{[]byte(`{"version":"3"}`)}, nil)(w, r)
	}))
	if _, err := client.CollectHealthInfo(context.Background(), HealthInfoOpts{
		Types: types, Deadline: 90 * time.Second, Anonymize: "strict",
	}, nil); err != nil {
		t.Fatalf("CollectHealthInfo: %v", err)
	}
	resp, _, err := client.ServerHealthInfo(context.Background(), types, 90*time.Second, "strict")
	if err != nil {
		t.Fatalf("ServerHealthInfo: %v", err)
	}
	resp.Body.Close()

	if got := collect.Get(HealthInfoFramesParam); got != HealthInfoFramesDelta {
		t.Fatalf("%s = %q, want %q", HealthInfoFramesParam, got, HealthInfoFramesDelta)
	}
	collect.Del(HealthInfoFramesParam)
	if !reflect.DeepEqual(collect, legacy) {
		t.Fatalf("query differs from ServerHealthInfo beyond %s\ncollect %v\nlegacy  %v", HealthInfoFramesParam, collect, legacy)
	}

	// A deadline that truncates to zero would end collection at once on
	// the server, so it is left out and the server's default applies.
	for _, d := range []time.Duration{0, 500 * time.Millisecond} {
		if _, err := client.CollectHealthInfo(context.Background(), HealthInfoOpts{Types: types, Deadline: d}, nil); err != nil {
			t.Fatalf("CollectHealthInfo: %v", err)
		}
		if collect.Has("deadline") {
			t.Fatalf("Deadline %v sent deadline=%q", d, collect.Get("deadline"))
		}
	}
}

func TestCollectHealthInfoBrokenStream(t *testing.T) {
	_, delta, _ := healthStreams(t)

	t.Run("cut mid-frame", func(t *testing.T) {
		frames := append([][]byte{}, delta[:3]...)
		frames = append(frames, []byte(`{"sys":{"errors":[{"addr":"node-1"},`))
		client := newHealthTestClient(t, streamHealthFrames(frames, nil))
		got, err := client.CollectHealthInfo(context.Background(), HealthInfoOpts{}, nil)
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("err = %v, want %v", err, io.ErrUnexpectedEOF)
		}
		if got.Version != HealthInfoVersion || len(got.Sys.CPUInfo) != 2 || len(got.Sys.Partitions) != 1 {
			t.Fatalf("partial report lost the frames before the cut: %s", mustJSON(t, got))
		}
	})

	t.Run("malformed later frame", func(t *testing.T) {
		frames := append([][]byte{}, delta[:3]...)
		frames = append(frames, []byte(`{"sys":}`), delta[3])
		client := newHealthTestClient(t, streamHealthFrames(frames, nil))
		got, err := client.CollectHealthInfo(context.Background(), HealthInfoOpts{}, nil)
		var syntaxErr *json.SyntaxError
		if !errors.As(err, &syntaxErr) {
			t.Fatalf("err = %v, want a *json.SyntaxError", err)
		}
		if got.Version != HealthInfoVersion || len(got.Sys.CPUInfo) != 2 || len(got.Sys.Partitions) != 1 {
			t.Fatalf("partial report lost the frames before the malformed one: %s", mustJSON(t, got))
		}
	})

	// A frame that is valid JSON but does not fit HealthInfo is decoded
	// part way: node-2 would take over node-1's errors.
	for name, bad := range map[string]string{
		"mistyped field":   `{"sys":{"errors":[{"addr":"node-2","errors":17}]}}`,
		"unmarshaler fail": `{"sys":{"errors":[{"addr":"node-2"}]},"timestamp":"not a time"}`,
	} {
		t.Run(name, func(t *testing.T) {
			frames := [][]byte{
				delta[0],
				[]byte(`{"sys":{"errors":[{"addr":"node-1","errors":["xfs"]}]}}`),
				[]byte(bad),
				delta[1],
			}
			client := newHealthTestClient(t, streamHealthFrames(frames, nil))
			calls := 0
			got, err := client.CollectHealthInfo(context.Background(), HealthInfoOpts{}, func(HealthInfo) { calls++ })
			if err == nil {
				t.Fatal("expected a decode error, got nil")
			}
			if calls != 2 {
				t.Fatalf("onFrame called %d times, want 2", calls)
			}
			if !reflect.DeepEqual(got, HealthInfo{}) {
				t.Fatalf("partly decoded report reached the caller: %s", mustJSON(t, got))
			}
		})
	}

	t.Run("client cancel", func(t *testing.T) {
		client := newHealthTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			streamHealthFrames(delta[:2], nil)(w, r)
			<-r.Context().Done()
		}))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		frames := 0
		got, err := client.CollectHealthInfo(ctx, HealthInfoOpts{}, func(HealthInfo) {
			if frames++; frames == 2 {
				cancel()
			}
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want %v", err, context.Canceled)
		}
		if len(got.Sys.CPUInfo) != 2 {
			t.Fatalf("partial report lost the frames before the cancel: %s", mustJSON(t, got))
		}
	})

	t.Run("no frames", func(t *testing.T) {
		client := newHealthTestClient(t, streamHealthFrames(nil, nil))
		if _, err := client.CollectHealthInfo(context.Background(), HealthInfoOpts{}, nil); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("err = %v, want %v", err, io.ErrUnexpectedEOF)
		}
	})

	t.Run("malformed first frame", func(t *testing.T) {
		client := newHealthTestClient(t, streamHealthFrames([][]byte{[]byte(`{"version":"3","error":"x","timestamp":"not a time"}`)}, nil))
		calls := 0
		got, err := client.CollectHealthInfo(context.Background(), HealthInfoOpts{}, func(HealthInfo) { calls++ })
		if err == nil {
			t.Fatal("expected a decode error, got nil")
		}
		if calls != 0 || got.Version != "" || got.Error != "" {
			t.Fatalf("unchecked first frame reached the caller: %d callbacks, report %s", calls, mustJSON(t, got))
		}
	})
}

func TestCollectHealthInfoRejectsFirstFrame(t *testing.T) {
	for name, tc := range map[string]struct {
		frame   string
		wantErr string
	}{
		"server error":    {`{"version":"3","error":"<Error><Code>XMinioAdminHealthCheckInProgress</Code></Error>"}`, "<Error><Code>XMinioAdminHealthCheckInProgress</Code></Error>"},
		"older version":   {`{"version":"2"}`, `unsupported health info version "2"`},
		"missing version": {`{"timestamp":"2026-11-24T00:00:00Z"}`, `unsupported health info version ""`},
	} {
		t.Run(name, func(t *testing.T) {
			client := newHealthTestClient(t, streamHealthFrames([][]byte{[]byte(tc.frame)}, nil))
			calls := 0
			got, err := client.CollectHealthInfo(context.Background(), HealthInfoOpts{}, func(HealthInfo) { calls++ })
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if calls != 0 || got.Version != "" {
				t.Fatalf("rejected frame reached the caller: %d callbacks, report %s", calls, mustJSON(t, got))
			}
		})
	}
}
