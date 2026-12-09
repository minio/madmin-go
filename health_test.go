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
	"net/http"
	"net/http/httptest"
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
