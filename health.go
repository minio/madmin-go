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
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/minio/madmin-go/v4/cgroup"
	"github.com/minio/madmin-go/v4/kernel"
	"github.com/prometheus/procfs"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/process"
	"github.com/shirou/gopsutil/v4/sensors"
)

// NodeCommon - Common fields across most node-specific health structs
type NodeCommon struct {
	Addr  string `json:"addr"`
	Error string `json:"error,omitempty"`
}

// GetAddr - return the address of the node
func (n *NodeCommon) GetAddr() string {
	return n.Addr
}

// SetAddr - set the address of the node
func (n *NodeCommon) SetAddr(addr string) {
	n.Addr = addr
}

// SetError - set the address of the node
func (n *NodeCommon) SetError(err string) {
	n.Error = err
}

const (
	// HealthInfoVersion0 is version 0
	HealthInfoVersion0 = ""
	// HealthInfoVersion1 is version 1
	HealthInfoVersion1 = "1"
	// HealthInfoVersion2 is version 2
	HealthInfoVersion2 = "2"
	// HealthInfoVersion3 is version 3
	HealthInfoVersion3 = "3"
	// HealthInfoVersion is current health info version.
	HealthInfoVersion = HealthInfoVersion3
)

const (
	SysErrAuditEnabled      = "audit is enabled"
	SysErrUpdatedbInstalled = "updatedb is installed"
)

const (
	SrvSELinux      = "selinux"
	SrvNotInstalled = "not-installed"
)

const (
	sysClassBlock = "/sys/class/block"
	sysClassDMI   = "/sys/class/dmi"
	runDevDataPfx = "/run/udev/data/b"
	devDir        = "/dev/"
	devLoopDir    = "/dev/loop"
)

// NodeInfo - Interface to abstract any struct that contains address/endpoint and error fields
type NodeInfo interface {
	GetAddr() string
	SetAddr(addr string)
	SetError(err string)
}

// SysErrors - contains a system error
type SysErrors struct {
	NodeCommon

	Errors []string `json:"errors,omitempty"`
}

// SysServices - info about services that affect minio
type SysServices struct {
	NodeCommon

	Services []SysService `json:"services,omitempty"`
}

// SysConfig - info about services that affect minio
type SysConfig struct {
	NodeCommon

	Config map[string]interface{} `json:"config,omitempty"`
}

// SysService - name and status of a sys service
type SysService struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

// CPUs contains all CPU information of a node.
type CPUs struct {
	NodeCommon

	CPUs         []CPU          `json:"cpus,omitempty"`
	CPUFreqStats []CPUFreqStats `json:"freq_stats,omitempty"`
}

// CPUFreqStats CPU frequency stats
type CPUFreqStats struct {
	Name     string `json:",omitempty"`
	Governor string `json:",omitempty"`

	// All these fields are not set, kept here for future purposes.
	CpuinfoCurrentFrequency  *uint64 `json:",omitempty"`
	CpuinfoMinimumFrequency  *uint64 `json:",omitempty"`
	CpuinfoMaximumFrequency  *uint64 `json:",omitempty"`
	CpuinfoTransitionLatency *uint64 `json:",omitempty"`
	ScalingCurrentFrequency  *uint64 `json:",omitempty"`
	ScalingMinimumFrequency  *uint64 `json:",omitempty"`
	ScalingMaximumFrequency  *uint64 `json:",omitempty"`
	AvailableGovernors       string  `json:",omitempty"`
	Driver                   string  `json:",omitempty"`
	RelatedCpus              string  `json:",omitempty"`
	SetSpeed                 string  `json:",omitempty"`
}

// AddCPUs adds CPU information from CPUs struct to CPUMetrics aggregated data.
// This follows the merge rules where metrics are accumulated in an order-independent way.
func (c *CPUs) AddCPUs(m *CPUMetrics) {
	if c == nil || m == nil {
		return
	}

	// Process CPU information
	for _, cpu := range c.CPUs {
		// Accumulate model name counts
		if cpu.ModelName != "" {
			if m.CPUByModel == nil {
				m.CPUByModel = make(map[string]int)
			}
			m.CPUByModel[strings.TrimSpace(cpu.ModelName)]++
		}

		// Accumulate MHz
		m.TotalMhz += cpu.Mhz

		// Accumulate cores
		m.TotalCores += cpu.Cores

		// Accumulate cache size (converting from int32 KB to int64 bytes)
		m.TotalCacheSize += int64(cpu.CacheSize) * 1024

		// Count CPU entries
		m.CPUCount++
	}

	// Process CPU frequency stats
	for _, freq := range c.CPUFreqStats {
		// Count governors
		if freq.Governor != "" {
			if m.GovernorFreq == nil {
				m.GovernorFreq = make(map[string]int)
			}
			m.GovernorFreq[strings.TrimSpace(freq.Governor)]++
		}

		// Accumulate current frequencies
		if freq.CpuinfoCurrentFrequency != nil {
			m.TotalCurrentFreq += *freq.CpuinfoCurrentFrequency
		}
		if freq.ScalingCurrentFrequency != nil {
			m.TotalScalingCurrentFreq += *freq.ScalingCurrentFrequency
		}

		// Handle min/max frequencies with proper initialization
		// Use FreqStatsCount to determine if this is the first frequency stat
		if freq.CpuinfoMinimumFrequency != nil {
			if m.FreqStatsCount == 0 || *freq.CpuinfoMinimumFrequency < m.MinCPUInfoFreq {
				m.MinCPUInfoFreq = *freq.CpuinfoMinimumFrequency
			}
		}

		if freq.CpuinfoMaximumFrequency != nil {
			if *freq.CpuinfoMaximumFrequency > m.MaxCPUInfoFreq {
				m.MaxCPUInfoFreq = *freq.CpuinfoMaximumFrequency
			}
		}

		if freq.ScalingMinimumFrequency != nil {
			if m.FreqStatsCount == 0 || *freq.ScalingMinimumFrequency < m.MinScalingFreq {
				m.MinScalingFreq = *freq.ScalingMinimumFrequency
			}
		}

		if freq.ScalingMaximumFrequency != nil {
			if *freq.ScalingMaximumFrequency > m.MaxScalingFreq {
				m.MaxScalingFreq = *freq.ScalingMaximumFrequency
			}
		}

		// Count frequency stats entries
		m.FreqStatsCount++
	}
}

// GetCPUs returns system's all CPU information.
func GetCPUs(ctx context.Context, addr string) CPUs {
	infos, err := cpu.InfoWithContext(ctx)
	if err != nil {
		return CPUs{
			NodeCommon: NodeCommon{
				Addr:  addr,
				Error: err.Error(),
			},
		}
	}

	// Get flags from first CPU for multithreading detection
	var flags []string
	if len(infos) > 0 {
		flags = infos[0].Flags
	}

	mtCapable, mtEnabled := detectMultithreading(flags)
	cpuMap := map[string]CPU{}
	for _, info := range infos {
		cpu, found := cpuMap[info.PhysicalID]
		if !found {
			cpu = CPU{
				VendorID:           info.VendorID,
				Family:             info.Family,
				Model:              info.Model,
				Stepping:           info.Stepping,
				PhysicalID:         info.PhysicalID,
				ModelName:          info.ModelName,
				Mhz:                info.Mhz,
				CacheSize:          info.CacheSize,
				Flags:              info.Flags,
				Microcode:          info.Microcode,
				MultithreadCapable: mtCapable,
				MultithreadEnabled: mtEnabled,
			}
		}
		cpu.Cores += int(info.Cores)
		cpuMap[info.PhysicalID] = cpu
	}

	cpus := []CPU{}
	for _, cpu := range cpuMap {
		cpus = append(cpus, cpu)
	}

	var errMsg string
	freqStats, err := getCPUFreqStats()
	if err != nil {
		errMsg = err.Error()
	}

	return CPUs{
		NodeCommon:   NodeCommon{Addr: addr, Error: errMsg},
		CPUs:         cpus,
		CPUFreqStats: freqStats,
	}
}

// detectMultithreading detects if CPU supports and has enabled Simultaneous Multithreading (SMT).
// SMT includes Intel Hyper-Threading and AMD SMT. Supported on Linux and Darwin.
// Returns nil pointers on unsupported platforms to omit fields from JSON.
func detectMultithreading(flags []string) (capable, enabled *bool) {
	switch runtime.GOOS {
	case "linux":
		return detectMultithreadingLinux(flags)
	case "darwin":
		return detectMultithreadingDarwin()
	default:
		return nil, nil
	}
}

func detectMultithreadingLinux(flags []string) (capable, enabled *bool) {
	// Check if CPU has "ht" flag (Hyper-Threading/SMT capability)
	hasHT := false
	for _, flag := range flags {
		if flag == "ht" {
			hasHT = true
			break
		}
	}

	// If not capable, it cannot be enabled
	if !hasHT {
		return &hasHT, &hasHT // false, false
	}

	// Use gopsutil's cross-platform CountsWithContext: parses /proc/cpuinfo and /sys/devices/system/cpu/*/topology/
	physicalCores, err := cpu.CountsWithContext(context.Background(), false)
	if err != nil {
		return nil, nil
	}
	logicalCores, err := cpu.CountsWithContext(context.Background(), true)
	if err != nil {
		return nil, nil
	}

	// Check if SMT is enabled: prefer sysfs, fallback to core count ratio
	mtEnabled := false
	if smtActive, err := readIntFromFile("/sys/devices/system/cpu/smt/active"); err == nil {
		mtEnabled = smtActive == 1
	} else if logicalCores > physicalCores {
		mtEnabled = true
	}

	return &hasHT, &mtEnabled
}

func detectMultithreadingDarwin() (capable, enabled *bool) {
	// Use gopsutil's cross-platform CountsWithContext: uses unix.SysctlUint32() for hw.physicalcpu/hw.logicalcpu
	physicalCount, err := cpu.CountsWithContext(context.Background(), false)
	if err != nil {
		return nil, nil
	}
	logicalCount, err := cpu.CountsWithContext(context.Background(), true)
	if err != nil {
		return nil, nil
	}

	hasMultithreading := logicalCount > physicalCount
	return &hasMultithreading, &hasMultithreading
}

// Partition contains disk partition's information.
type Partition struct {
	Error string `json:"error,omitempty"`

	Device       string `json:"device,omitempty"`
	Major        uint32 `json:"major"`
	Minor        uint32 `json:"minor"`
	Model        string `json:"model,omitempty"`
	Revision     string `json:"revision,omitempty"`
	Mountpoint   string `json:"mountpoint,omitempty"`
	FSType       string `json:"fs_type,omitempty"`
	MountOptions string `json:"mount_options,omitempty"`
	MountFSType  string `json:"mount_fs_type,omitempty"`
	SpaceTotal   uint64 `json:"space_total,omitempty"`
	SpaceFree    uint64 `json:"space_free,omitempty"`
	InodeTotal   uint64 `json:"inode_total,omitempty"`
	InodeFree    uint64 `json:"inode_free,omitempty"`
	FstabSource  string `json:"fstab_source,omitempty"` // source from /etc/fstab (UUID=, LABEL=, or device path)

	// SMART is not set by servers.
	//
	// Deprecated: use DriveSMART.
	SMART *SMARTInfo `json:"smart,omitempty"`

	// DriveSMART holds the S.M.A.R.T. data of the drive backing this partition. A
	// server may leave it out for a drive that needs no attention; every drive
	// whose SMART data was read is counted in the node's Partitions.SMARTSummary.
	DriveSMART *DriveSMART `json:"drive_smart,omitempty"`
}

// DriveSMART holds the S.M.A.R.T. values of one drive that health checks use:
// its temperature and thermal history. Temperatures, limits and power-on hours
// are omitted when 0, which means not reported: NVMe uses 0 for an unreported
// temperature or limit, and no running drive reads 0 °C. The NVMe time
// counters are always sent, as 0 there is a reading.
type DriveSMART struct {
	Temperature  int    `json:"temperature,omitempty"`    // Celsius
	PowerOnHours uint64 `json:"power_on_hours,omitempty"` // also 0 within a new drive's first hour

	NVMe *DriveSMARTNVMe `json:"nvme,omitempty"`
}

// DriveSMARTNVMe holds the thermal data of an NVMe drive.
type DriveSMARTNVMe struct {
	// Lifetime counters. WarningTempTime counts minutes at or above WCTEMP and
	// below CCTEMP, CritCompTime minutes at or above CCTEMP.
	// ThermalManagementTime is the time throttled by host controlled thermal
	// management, TMT1 and TMT2 added together.
	WarningTempTime       uint64 `json:"warning_temp_time"`       // minutes
	CritCompTime          uint64 `json:"crit_comp_time"`          // minutes
	ThermalManagementTime uint64 `json:"thermal_management_time"` // seconds

	// Composite temperature thresholds (WCTEMP/CCTEMP) in Celsius.
	WarningTempThreshold  int `json:"warning_temp_threshold,omitempty"`
	CriticalTempThreshold int `json:"critical_temp_threshold,omitempty"`

	// HottestSensorTemp is the highest reading of temperature sensors 1-8 in
	// Celsius. Where each sensor sits is vendor specific, and WCTEMP/CCTEMP
	// apply to the composite Temperature only.
	HottestSensorTemp int `json:"hottest_sensor_temp,omitempty"`
}

// DriveSMARTSummary sums up the drives of a node whose SMART data was read.
type DriveSMARTSummary struct {
	Drives         int `json:"drives"`                    // drives whose SMART data was read
	MaxTemperature int `json:"max_temperature,omitempty"` // hottest of their temperatures, Celsius
}

// NetSettings - rx/tx settings of an interface
type NetSettings struct {
	// hardware capacity
	RxMaxPending uint32 `json:"rx_max_pending"`
	TxMaxPending uint32 `json:"tx_max_pending"`
	MaxCombined  uint32 `json:"max_combined"`

	// configured limits
	RxPending     uint32 `json:"rx_pending"`
	TxPending     uint32 `json:"tx_pending"`
	CombinedCount uint32 `json:"combined_count"`
}

// NetInfo contains information about a network inerface
type NetInfo struct {
	NodeCommon
	Interface       string       `json:"interface,omitempty"`
	Driver          string       `json:"driver,omitempty"`
	DriverVersion   string       `json:"driver_version,omitempty"`
	FirmwareVersion string       `json:"firmware_version,omitempty"`
	BusInfo         string       `json:"bus_info,omitempty"`
	Settings        *NetSettings `json:"settings,omitempty"`
}

// Partitions contains all disk partitions information of a node.
type Partitions struct {
	NodeCommon

	Partitions []Partition `json:"partitions,omitempty"`

	// SMARTSummary covers every drive of the node whose SMART data was read,
	// including those without per-partition SMART data.
	SMARTSummary *DriveSMARTSummary `json:"smart_summary,omitempty"`
}

// driveHwInfo contains hardware information about a drive
type driveHwInfo struct {
	Model    string
	Revision string
	Major    uint32
	Minor    uint32
}

func getDriveHwInfo(partDevice string) (info driveHwInfo, err error) {
	partDevName := strings.ReplaceAll(partDevice, devDir, "")
	devPath := path.Join(sysClassBlock, partDevName, "dev")

	_, err = os.Stat(devPath)
	if err != nil {
		return info, err
	}

	var data []byte
	data, err = os.ReadFile(devPath)
	if err != nil {
		return info, err
	}

	majorMinor := strings.TrimSpace(string(data))
	mm := strings.SplitN(majorMinor, ":", 2)
	major, err := strconv.ParseUint(mm[0], 10, 32)
	if err == nil {
		info.Major = uint32(major)
	}
	minor, err := strconv.ParseUint(mm[1], 10, 32)
	if err == nil {
		info.Minor = uint32(minor)
	}

	driveInfoPath := runDevDataPfx + majorMinor

	var f *os.File
	f, err = os.Open(driveInfoPath)
	if err != nil {
		return info, err
	}
	defer f.Close()

	buf := bufio.NewScanner(f)
	for buf.Scan() {
		field := strings.SplitN(buf.Text(), "=", 2)
		if len(field) == 2 {
			if field[0] == "E:ID_MODEL" {
				info.Model = field[1]
			}
			if field[0] == "E:ID_REVISION" {
				info.Revision = field[1]
			}
			if len(info.Model) > 0 && len(info.Revision) > 0 {
				break
			}
		}
	}

	return info, err
}

// parseFstab reads /etc/fstab and returns a map of mountpoint to source device specification.
// The source can be a device path (/dev/sdb1), UUID (UUID=xxx), or LABEL (LABEL=xxx).
func parseFstab() map[string]string {
	result := make(map[string]string)

	file, err := os.Open("/etc/fstab")
	if err != nil {
		return result
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// fstab format: <source> <mountpoint> <type> <options> <dump> <pass>
		// Fields are separated by whitespace (spaces or tabs)
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}

		source := fields[0]
		mountpoint := fields[1]
		result[mountpoint] = source
	}

	return result
}

// GetPartitions returns all disk partitions information of a node running linux only operating system.
func GetPartitions(ctx context.Context, addr string) Partitions {
	if runtime.GOOS != "linux" {
		return Partitions{
			NodeCommon: NodeCommon{
				Addr:  addr,
				Error: "unsupported operating system " + runtime.GOOS,
			},
		}
	}

	parts, err := disk.PartitionsWithContext(ctx, false)
	if err != nil {
		return Partitions{
			NodeCommon: NodeCommon{
				Addr:  addr,
				Error: err.Error(),
			},
		}
	}

	partitions := []Partition{}

	// Parse /etc/fstab once to look up mount sources
	fstabEntries := parseFstab()

	for i := range parts {
		usage, err := disk.UsageWithContext(ctx, parts[i].Mountpoint)
		if err != nil {
			partitions = append(partitions, Partition{
				Device: parts[i].Device,
				Error:  err.Error(),
			})
		} else {
			var di driveHwInfo
			device := parts[i].Device
			if strings.HasPrefix(device, devDir) && !strings.HasPrefix(device, devLoopDir) {
				// ignore any error in finding device model
				di, _ = getDriveHwInfo(device)
			}

			partitions = append(partitions, Partition{
				Device:       device,
				Mountpoint:   parts[i].Mountpoint,
				FSType:       parts[i].Fstype,
				MountOptions: strings.Join(parts[i].Opts, ","),
				MountFSType:  usage.Fstype,
				SpaceTotal:   usage.Total,
				SpaceFree:    usage.Free,
				InodeTotal:   usage.InodesTotal,
				InodeFree:    usage.InodesFree,
				Model:        di.Model,
				Revision:     di.Revision,
				Major:        di.Major,
				Minor:        di.Minor,
				FstabSource:  fstabEntries[parts[i].Mountpoint],
			})
		}
	}

	return Partitions{
		NodeCommon: NodeCommon{Addr: addr},
		Partitions: partitions,
	}
}

// OSInfo contains operating system's information.
type OSInfo struct {
	NodeCommon

	Info    host.InfoStat             `json:"info,omitempty"`
	Sensors []sensors.TemperatureStat `json:"sensors,omitempty"`
}

// AddOSInfo adds OS information including sensors to OSMetrics aggregated data.
// This follows the merge rules where metrics are accumulated in an order-independent way.
func (o *OSInfo) AddOSInfo(m *OSMetrics) {
	if o == nil || m == nil {
		return
	}

	// Process sensor information
	if len(o.Sensors) > 0 {
		if m.Sensors == nil {
			m.Sensors = make(map[string]SensorMetrics)
		}

		for _, sensor := range o.Sensors {
			existing := m.Sensors[sensor.SensorKey]

			// Initialize or update min/max
			if existing.Count == 0 {
				// First reading for this sensor
				existing.MinTemp = sensor.Temperature
				existing.MaxTemp = sensor.Temperature
			} else {
				if sensor.Temperature < existing.MinTemp {
					existing.MinTemp = sensor.Temperature
				}
				if sensor.Temperature > existing.MaxTemp {
					existing.MaxTemp = sensor.Temperature
				}
			}

			// Accumulate total for averaging
			existing.TotalTemp += sensor.Temperature
			existing.Count++

			// Check if temperature exceeds critical threshold
			// Only count if Critical is non-zero (valid threshold)
			if sensor.Critical > 0 && sensor.Temperature > sensor.Critical {
				existing.ExceedsCritical++
			}

			m.Sensors[sensor.SensorKey] = existing
		}
	}
}

// TimeInfo contains current time with timezone, and
// the roundtrip duration when fetching it remotely
type TimeInfo struct {
	CurrentTime       time.Time `json:"current_time"`
	RoundtripDuration int32     `json:"roundtrip_duration"`
	TimeZone          string    `json:"time_zone"`
}

// XFSErrorConfigs - stores the error configs of all XFS devices on the server
type XFSErrorConfigs struct {
	Configs []XFSErrorConfig `json:"configs,omitempty"`
	Error   string           `json:"error,omitempty"`
}

// XFSErrorConfig - stores XFS error configuration info for max_retries
type XFSErrorConfig struct {
	ConfigFile string `json:"config_file"`
	MaxRetries int    `json:"max_retries"`
}

// GetOSInfo returns linux only operating system's information.
func GetOSInfo(ctx context.Context, addr string) OSInfo {
	osInfo := OSInfo{
		NodeCommon: NodeCommon{Addr: addr},
	}
	osInfo.Sensors, _ = sensors.TemperaturesWithContext(ctx)

	kr, err := kernel.CurrentRelease()
	if err != nil {
		osInfo.Error += fmt.Sprintf("[kernel.CurrentRelease: %q]", err.Error())
	}

	info, err := host.InfoWithContext(ctx)
	if err != nil {
		osInfo.Error += fmt.Sprintf("[host.Info: %q]", err.Error())
	} else {
		info.KernelVersion = kr
		osInfo.Info = *info
	}

	return osInfo
}

// GetSysConfig returns config values from the system
// (only those affecting minio performance)
func GetSysConfig(_ context.Context, addr string) SysConfig {
	sc := SysConfig{
		NodeCommon: NodeCommon{Addr: addr},
		Config:     map[string]interface{}{},
	}
	proc, err := procfs.Self()
	if err != nil {
		sc.Error = "rlimit: " + err.Error()
	} else {
		limits, err := proc.Limits()
		if err != nil {
			sc.Error = "rlimit: " + err.Error()
		} else {
			sc.Config["rlimit-max"] = limits.OpenFiles
		}
	}

	zone, _ := time.Now().Zone()
	sc.Config["time-info"] = TimeInfo{
		CurrentTime: time.Now(),
		TimeZone:    zone,
	}

	xfsErrorConfigs := getXFSErrorMaxRetries()
	if len(xfsErrorConfigs.Configs) > 0 || len(xfsErrorConfigs.Error) > 0 {
		sc.Config["xfs-error-config"] = xfsErrorConfigs
	}

	sc.Config["thp-config"] = getTHPConfigs()

	procCmdLine, err := getProcCmdLine()
	if err != nil {
		errMsg := "proc-cmdline: " + err.Error()
		if len(sc.Error) == 0 {
			sc.Error = errMsg
		} else {
			sc.Error = sc.Error + ", " + errMsg
		}
	} else {
		sc.Config["proc-cmdline"] = procCmdLine
	}

	return sc
}

func readIntFromFile(filePath string) (num int, err error) {
	var file *os.File
	file, err = os.Open(filePath)
	if err != nil {
		return num, err
	}
	defer file.Close()

	var data []byte
	data, err = io.ReadAll(file)
	if err != nil {
		return num, err
	}

	return strconv.Atoi(strings.TrimSpace(string(data)))
}

func getTHPConfigs() map[string]string {
	configs := map[string]string{}
	captureTHPConfig(configs, "/sys/kernel/mm/transparent_hugepage/enabled", "enabled")
	captureTHPConfig(configs, "/sys/kernel/mm/transparent_hugepage/defrag", "defrag")
	captureTHPConfig(configs, "/sys/kernel/mm/transparent_hugepage/khugepaged/max_ptes_none", "max_ptes_none")
	return configs
}

func getProcCmdLine() ([]string, error) {
	fs, err := procfs.NewDefaultFS()
	if err != nil {
		return nil, err
	}
	return fs.CmdLine()
}

func captureTHPConfig(configs map[string]string, filePath string, cfgName string) {
	errFieldName := cfgName + "_error"
	data, err := os.ReadFile(filePath)
	if err != nil {
		configs[errFieldName] = err.Error()
		return
	}
	configs[cfgName] = strings.TrimSpace(string(data))
}

func getXFSErrorMaxRetries() XFSErrorConfigs {
	xfsErrCfgPattern := "/sys/fs/xfs/*/error/metadata/*/max_retries"
	configFiles, err := filepath.Glob(xfsErrCfgPattern)
	if err != nil {
		return XFSErrorConfigs{Error: err.Error()}
	}

	configs := []XFSErrorConfig{}
	var errMsg string
	for _, configFile := range configFiles {
		maxRetries, err := readIntFromFile(configFile)
		if err != nil {
			errMsg = err.Error()
			break
		}
		configs = append(configs, XFSErrorConfig{
			ConfigFile: configFile,
			MaxRetries: maxRetries,
		})
	}
	return XFSErrorConfigs{
		Configs: configs,
		Error:   errMsg,
	}
}

// ProductInfo defines a host's product information
type ProductInfo struct {
	NodeCommon

	Family       string `json:"family,omitempty"`
	Name         string `json:"name,omitempty"`
	Vendor       string `json:"vendor,omitempty"`
	SerialNumber string `json:"serial_number,omitempty"`
	UUID         string `json:"uuid,omitempty"`
	SKU          string `json:"sku,omitempty"`
	Version      string `json:"version,omitempty"`
}

func getDMIInfo(ask string) string {
	value, err := os.ReadFile(path.Join(sysClassDMI, "id", ask))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(value))
}

// GetProductInfo returns a host's product information
func GetProductInfo(addr string) ProductInfo {
	return ProductInfo{
		NodeCommon:   NodeCommon{Addr: addr},
		Family:       getDMIInfo("product_family"),
		Name:         getDMIInfo("product_name"),
		Vendor:       getDMIInfo("sys_vendor"),
		SerialNumber: getDMIInfo("product_serial"),
		UUID:         getDMIInfo("product_uuid"),
		SKU:          getDMIInfo("product_sku"),
		Version:      getDMIInfo("product_version"),
	}
}

// GetSysServices returns info of sys services that affect minio
func GetSysServices(_ context.Context, addr string) SysServices {
	ss := SysServices{
		NodeCommon: NodeCommon{Addr: addr},
		Services:   []SysService{},
	}
	srv, e := getSELinuxInfo()
	if e != nil {
		ss.Error = e.Error()
	} else {
		ss.Services = append(ss.Services, srv)
	}

	return ss
}

func getSELinuxInfo() (SysService, error) {
	ss := SysService{Name: SrvSELinux}

	file, err := os.Open("/etc/selinux/config")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			ss.Status = SrvNotInstalled
			return ss, nil
		}
		return ss, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		tokens := strings.SplitN(strings.TrimSpace(scanner.Text()), "=", 2)
		if len(tokens) == 2 && tokens[0] == "SELINUX" {
			ss.Status = tokens[1]
			return ss, nil
		}
	}

	return ss, scanner.Err()
}

// GetSysErrors returns issues in system setup/config
func GetSysErrors(_ context.Context, addr string) SysErrors {
	se := SysErrors{NodeCommon: NodeCommon{Addr: addr}}
	if runtime.GOOS != "linux" {
		return se
	}

	ae, err := isAuditEnabled()
	if err != nil {
		se.Error = "audit: " + err.Error()
	} else if ae {
		se.Errors = append(se.Errors, SysErrAuditEnabled)
	}

	_, err = exec.LookPath("updatedb")
	if err == nil {
		se.Errors = append(se.Errors, SysErrUpdatedbInstalled)
	} else if !strings.HasSuffix(err.Error(), exec.ErrNotFound.Error()) {
		errMsg := "updatedb: " + err.Error()
		if len(se.Error) == 0 {
			se.Error = errMsg
		} else {
			se.Error = se.Error + ", " + errMsg
		}
	}

	return se
}

// Audit is enabled if either `audit=1` is present in /proc/cmdline
// or the `kauditd` process is running
func isAuditEnabled() (bool, error) {
	file, err := os.Open("/proc/cmdline")
	if err != nil {
		return false, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), "audit=1") {
			return true, nil
		}
	}

	return isKauditdRunning()
}

func isKauditdRunning() (bool, error) {
	procs, err := process.Processes()
	if err != nil {
		return false, err
	}
	for _, proc := range procs {
		pname, err := proc.Name()
		if err == nil && pname == "kauditd" {
			return true, nil
		}
	}
	return false, nil
}

// Get the final system memory limit chosen by the user.
// by default without any configuration on a vanilla Linux
// system you would see physical RAM limit. If cgroup
// is configured at some point in time this function
// would return the memory limit chosen for the given pid.
func getMemoryLimit(sysLimit uint64) uint64 {
	// Following code is deliberately ignoring the error.
	cGroupLimit, err := cgroup.GetMemoryLimit(os.Getpid())
	if err == nil && cGroupLimit <= sysLimit {
		// cgroup limit is lesser than system limit means
		// user wants to limit the memory usage further
		return cGroupLimit
	}

	return sysLimit
}

// GetMemInfo returns system's RAM and swap information.
func GetMemInfo(ctx context.Context, addr string) MemInfo {
	meminfo, err := mem.VirtualMemoryWithContext(ctx)
	if err != nil {
		return MemInfo{
			NodeCommon: NodeCommon{
				Addr:  addr,
				Error: err.Error(),
			},
		}
	}

	swapinfo, err := mem.SwapMemoryWithContext(ctx)
	if err != nil {
		return MemInfo{
			NodeCommon: NodeCommon{
				Addr:  addr,
				Error: err.Error(),
			},
		}
	}

	return MemInfo{
		NodeCommon:     NodeCommon{Addr: addr},
		Total:          meminfo.Total,
		Used:           meminfo.Used,
		Free:           meminfo.Free,
		Available:      meminfo.Available,
		Shared:         meminfo.Shared,
		Cache:          meminfo.Cached,
		Buffers:        meminfo.Buffers,
		SwapSpaceTotal: swapinfo.Total,
		SwapSpaceFree:  swapinfo.Free,
		Limit:          getMemoryLimit(meminfo.Total),
	}
}

// ProcInfo contains current process's information.
type ProcInfo struct {
	NodeCommon

	PID            int32                      `json:"pid,omitempty"`
	IsBackground   bool                       `json:"is_background,omitempty"`
	CPUPercent     float64                    `json:"cpu_percent,omitempty"`
	ChildrenPIDs   []int32                    `json:"children_pids,omitempty"`
	CmdLine        string                     `json:"cmd_line,omitempty"`
	NumConnections int                        `json:"num_connections,omitempty"`
	CreateTime     int64                      `json:"create_time,omitempty"`
	CWD            string                     `json:"cwd,omitempty"`
	ExecPath       string                     `json:"exec_path,omitempty"`
	GIDs           []int32                    `json:"gids,omitempty"`
	IOCounters     process.IOCountersStat     `json:"iocounters,omitempty"`
	IsRunning      bool                       `json:"is_running,omitempty"`
	MemInfo        process.MemoryInfoStat     `json:"mem_info,omitempty"`
	MemMaps        []process.MemoryMapsStat   `json:"mem_maps,omitempty"`
	MemPercent     float32                    `json:"mem_percent,omitempty"`
	Name           string                     `json:"name,omitempty"`
	Nice           int32                      `json:"nice,omitempty"`
	NumCtxSwitches process.NumCtxSwitchesStat `json:"num_ctx_switches,omitempty"`
	NumFDs         int32                      `json:"num_fds,omitempty"`
	NumThreads     int32                      `json:"num_threads,omitempty"`
	PageFaults     process.PageFaultsStat     `json:"page_faults,omitempty"`
	PPID           int32                      `json:"ppid,omitempty"`
	Status         string                     `json:"status,omitempty"`
	TGID           int32                      `json:"tgid,omitempty"`
	Times          cpu.TimesStat              `json:"times,omitempty"`
	UIDs           []int32                    `json:"uids,omitempty"`
	Username       string                     `json:"username,omitempty"`

	// DStateThreads is the per-process snapshot of threads currently in
	// uninterruptible disk sleep (D), captured for `mc support diag`.
	// Populated only when the diag collector finds threads in D and the
	// node has dwell history; nil otherwise (e.g. realtime ProcInfo
	// callers that don't request thread diagnostics).
	DStateThreads *DStateThreadsDiag `json:"dstate_threads,omitempty"`
}

func aTob[a, b any](aa []a, conv func(item a) b) []b {
	bb := make([]b, len(aa))
	for i, va := range aa {
		bb[i] = conv(va)
	}
	return bb
}

// GetProcInfo returns current MinIO process information.
func GetProcInfo(ctx context.Context, addr string) ProcInfo {
	pid := int32(syscall.Getpid())

	procInfo := ProcInfo{
		NodeCommon: NodeCommon{Addr: addr},
		PID:        pid,
	}
	var err error

	proc, err := process.NewProcess(pid)
	if err != nil {
		procInfo.Error = err.Error()
		return procInfo
	}

	procInfo.IsBackground, err = proc.BackgroundWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[BackgroundWithContext: %q]", err.Error())
	}

	procInfo.CPUPercent, err = proc.CPUPercentWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[CPUPercentWithContext: %q]", err.Error())
	}

	procInfo.ChildrenPIDs = []int32{}
	children, _ := proc.ChildrenWithContext(ctx)
	for i := range children {
		procInfo.ChildrenPIDs = append(procInfo.ChildrenPIDs, children[i].Pid)
	}

	procInfo.CmdLine, err = proc.CmdlineWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[CmdlineWithContext: %q]", err.Error())
	}

	connections, err := proc.ConnectionsWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[ConnectionsWithContext: %q]", err.Error())
	} else {
		procInfo.NumConnections = len(connections)
	}

	procInfo.CreateTime, err = proc.CreateTimeWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[CreateTimeWithContext: %q]", err.Error())
	}

	procInfo.CWD, err = proc.CwdWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[CwdWithContext: %q]", err.Error())
	}

	procInfo.ExecPath, err = proc.ExeWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[ExeWithContext: %q]", err.Error())
	}

	gids, err := proc.GidsWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[GidsWithContext: %q]", err.Error())
	} else {
		procInfo.GIDs = aTob[uint32, int32](gids, func(item uint32) int32 {
			return int32(item)
		})
	}

	ioCounters, err := proc.IOCountersWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[IOCountersWithContext: %q]", err.Error())
	} else {
		procInfo.IOCounters = *ioCounters
	}

	procInfo.IsRunning, err = proc.IsRunningWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[IsRunningWithContext: %q]", err.Error())
	}

	memInfo, err := proc.MemoryInfoWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[MemoryInfoWithContext: %q]", err.Error())
	} else {
		procInfo.MemInfo = *memInfo
	}

	memMaps, err := proc.MemoryMapsWithContext(ctx, true)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[MemoryMapsWithContext: %q]", err.Error())
	} else {
		procInfo.MemMaps = *memMaps
	}

	procInfo.MemPercent, err = proc.MemoryPercentWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[MemoryPercentWithContext: %q]", err.Error())
	}

	procInfo.Name, err = proc.NameWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[NameWithContext: %q]", err.Error())
	}

	procInfo.Nice, err = proc.NiceWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[NiceWithContext: %q]", err.Error())
	}

	numCtxSwitches, err := proc.NumCtxSwitchesWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[NumCtxSwitchesWithContext: %q]", err.Error())
	} else {
		procInfo.NumCtxSwitches = *numCtxSwitches
	}

	procInfo.NumFDs, err = proc.NumFDsWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[NumFDsWithContext: %q]", err.Error())
	}

	procInfo.NumThreads, err = proc.NumThreadsWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[NumThreadsWithContext: %q]", err.Error())
	}

	pageFaults, err := proc.PageFaultsWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[PageFaultsWithContext: %q]", err.Error())
	} else {
		procInfo.PageFaults = *pageFaults
	}

	procInfo.PPID, _ = proc.PpidWithContext(ctx)

	status, err := proc.StatusWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[StatusWithContext: %q]", err.Error())
	} else {
		procInfo.Status = status[0]
	}

	procInfo.TGID, err = proc.Tgid()
	if err != nil {
		procInfo.Error += fmt.Sprintf("[Tgid: %q]", err.Error())
	}

	times, err := proc.TimesWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[TimesWithContext: %q]", err.Error())
	} else {
		procInfo.Times = *times
	}

	uids, err := proc.UidsWithContext(ctx)
	if err != nil {
		procInfo.Error += fmt.Sprintf("[UidsWithContext: %q]", err.Error())
	} else {
		procInfo.UIDs = aTob[uint32, int32](uids, func(item uint32) int32 {
			return int32(item)
		})
	}

	// In certain environments, it is not possible to get username e.g. minio-operator
	// Plus it's not a serious error. So ignore error if any.
	procInfo.Username, err = proc.UsernameWithContext(ctx)
	if err != nil {
		procInfo.Username = "<non-root>"
	}

	return procInfo
}

// AddProcInfo aggregates process information into ProcessMetrics
func (p *ProcInfo) AddProcInfo(metrics *ProcessMetrics) {
	if p == nil || metrics == nil {
		return
	}

	// Set collection time
	metrics.CollectedAt = time.Now()
	metrics.Nodes = 1
	metrics.Count++

	// Aggregate numeric values
	metrics.TotalCPUPercent += p.CPUPercent
	metrics.TotalNumConnections += p.NumConnections

	// Convert CreateTime (timestamp in milliseconds since epoch) to running seconds
	if p.CreateTime > 0 {
		createTimeSeconds := float64(p.CreateTime) / 1000.0
		nowSeconds := float64(time.Now().Unix())
		runningSecs := nowSeconds - createTimeSeconds
		metrics.TotalRunningSecs += runningSecs
	}

	metrics.TotalNumFDs += int64(p.NumFDs)
	metrics.TotalNumThreads += int64(p.NumThreads)
	metrics.TotalNice += int64(p.Nice)

	// Count boolean fields
	if p.IsBackground {
		metrics.BackgroundProcesses++
	}
	if p.IsRunning {
		metrics.RunningProcesses++
	}

	// Aggregate memory info
	metrics.MemInfo.RSS += p.MemInfo.RSS
	metrics.MemInfo.VMS += p.MemInfo.VMS
	// Note: Some fields like HWM, Data, Stack, Locked, Swap, Shared may not be available on all platforms
	// For basic compatibility, only use RSS and VMS which are most commonly available
	metrics.MemInfo.Count++

	// Aggregate IO counters
	metrics.IOCounters.ReadCount += p.IOCounters.ReadCount
	metrics.IOCounters.WriteCount += p.IOCounters.WriteCount
	metrics.IOCounters.ReadBytes += p.IOCounters.ReadBytes
	metrics.IOCounters.WriteBytes += p.IOCounters.WriteBytes
	metrics.IOCounters.Count++

	// Aggregate context switches
	metrics.NumCtxSwitches.Voluntary += p.NumCtxSwitches.Voluntary
	metrics.NumCtxSwitches.Involuntary += p.NumCtxSwitches.Involuntary
	metrics.NumCtxSwitches.Count++

	// Aggregate page faults
	metrics.PageFaults.MinorFaults += p.PageFaults.MinorFaults
	metrics.PageFaults.MajorFaults += p.PageFaults.MajorFaults
	metrics.PageFaults.ChildMinorFaults += p.PageFaults.ChildMinorFaults
	metrics.PageFaults.ChildMajorFaults += p.PageFaults.ChildMajorFaults
	metrics.PageFaults.Count++

	// Aggregate CPU times
	metrics.CPUTimes.User += p.Times.User
	metrics.CPUTimes.System += p.Times.System
	metrics.CPUTimes.Idle += p.Times.Idle
	metrics.CPUTimes.Nice += p.Times.Nice
	metrics.CPUTimes.Iowait += p.Times.Iowait
	metrics.CPUTimes.Irq += p.Times.Irq
	metrics.CPUTimes.Softirq += p.Times.Softirq
	metrics.CPUTimes.Steal += p.Times.Steal
	metrics.CPUTimes.Guest += p.Times.Guest
	metrics.CPUTimes.GuestNice += p.Times.GuestNice
	metrics.CPUTimes.Count++

	// Aggregate memory maps (platform-specific)
	addMemoryMaps(p.MemMaps, &metrics.MemMaps)
}

// SysInfo - Includes hardware and system information of the MinIO cluster
type SysInfo struct {
	CPUInfo        []CPUs         `json:"cpus,omitempty"`
	Partitions     []Partitions   `json:"partitions,omitempty"`
	OSInfo         []OSInfo       `json:"osinfo,omitempty"`
	MemInfo        []MemInfo      `json:"meminfo,omitempty"`
	ProcInfo       []ProcInfo     `json:"procinfo,omitempty"`
	NetInfo        []NetInfo      `json:"netinfo,omitempty"`
	SysErrs        []SysErrors    `json:"errors,omitempty"`
	SysServices    []SysServices  `json:"services,omitempty"`
	SysConfig      []SysConfig    `json:"config,omitempty"`
	ProductInfo    []ProductInfo  `json:"productinfo,omitempty"`
	KubernetesInfo KubernetesInfo `json:"kubernetes"`
}

// DeploymentInfo contains diagnostic information about the AIStor deployment
// managed by the operator.
type DeploymentInfo struct {
	Operator    OperatorInfo    `json:"operator"`
	ObjectStore ObjectStoreInfo `json:"objectStore"`
	KES         *KESInfo        `json:"kes,omitempty"`
	// Flavor is the Kubernetes flavor the operator detected: "openshift",
	// "eks", or "" for any other cluster or when not reported.
	Flavor string `json:"flavor,omitempty"`
}

// OperatorInfo contains information about the AIStor operator.
type OperatorInfo struct {
	Version   string `json:"version"`
	Image     string `json:"image,omitempty"`
	HelmChart string `json:"helmChart,omitempty"`
}

// ObjectStoreInfo contains information about the ObjectStore deployment.
type ObjectStoreInfo struct {
	Image        string `json:"image"`
	SidecarImage string `json:"sidecarImage"`
	HelmChart    string `json:"helmChart,omitempty"`

	// StorageClasses lists the distinct StorageClasses of the pools' volume
	// claims, sorted; nil = not reported.
	StorageClasses []string `json:"storageClasses,omitempty"`
}

// KESInfo contains information about the KES deployment.
type KESInfo struct {
	Image        string `json:"image,omitempty"`
	SidecarImage string `json:"sidecarImage,omitempty"`
}

// KubernetesInfo - Information about the kubernetes platform
type KubernetesInfo struct {
	Major      string          `json:"major,omitempty"`
	Minor      string          `json:"minor,omitempty"`
	GitVersion string          `json:"gitVersion,omitempty"`
	GitCommit  string          `json:"gitCommit,omitempty"`
	BuildDate  time.Time       `json:"buildDate,omitempty"`
	Platform   string          `json:"platform,omitempty"`
	Deployment *DeploymentInfo `json:"deployment,omitempty"`
	Error      string          `json:"error,omitempty"`
}

// SpeedTestResults - Includes perf test results of the MinIO cluster
type SpeedTestResults struct {
	DrivePerf []DriveSpeedTestResult `json:"drive,omitempty"`
	ObjPerf   []SpeedTestResult      `json:"obj,omitempty"`
	NetPerf   []NetperfNodeResult    `json:"net,omitempty"`
	Error     string                 `json:"error,omitempty"`
}

// MinioConfig contains minio configuration of a node.
type MinioConfig struct {
	Error string `json:"error,omitempty"`

	Config interface{} `json:"config,omitempty"`
}

// ServerInfo holds server information
type ServerInfo struct {
	State          string            `json:"state,omitempty"`
	Endpoint       string            `json:"endpoint,omitempty"`
	Uptime         int64             `json:"uptime,omitempty"`
	Version        string            `json:"version,omitempty"`
	CommitID       string            `json:"commitID,omitempty"`
	Network        map[string]string `json:"network,omitempty"`
	Drives         []Disk            `json:"drives,omitempty"`
	PoolNumber     int               `json:"poolNumber,omitempty"` // Only set if len(PoolNumbers) == 1
	PoolNumbers    []int             `json:"poolNumbers,omitempty"`
	MemStats       MemStats          `json:"mem_stats"`
	GoMaxProcs     int               `json:"go_max_procs"`
	NumCPU         int               `json:"num_cpu"`
	RuntimeVersion string            `json:"runtime_version"`
	MinioEnvVars   map[string]string `json:"minio_env_vars,omitempty"`
	Edition        string            `json:"edition"`
	License        *LicenseInfo      `json:"license,omitempty"`
	APIVersion     *APIVersion       `json:"api_version,omitempty"`
}

// MinioInfo contains MinIO server and object storage information.
type MinioInfo struct {
	Mode         string                         `json:"mode,omitempty"`
	Domain       []string                       `json:"domain,omitempty"`
	Region       string                         `json:"region,omitempty"`
	SQSARN       []string                       `json:"sqsARN,omitempty"`
	DeploymentID string                         `json:"deploymentID,omitempty"`
	Buckets      Buckets                        `json:"buckets,omitempty"`
	BucketQuota  *BucketQuotaDiag               `json:"bucket_quota,omitempty"`
	Lifecycle    *BucketLifecycleDiag           `json:"bucket_lifecycle,omitempty"`
	Objects      Objects                        `json:"objects,omitempty"`
	Usage        Usage                          `json:"usage,omitempty"`
	Services     Services                       `json:"services,omitempty"`
	Backend      interface{}                    `json:"backend,omitempty"`
	Servers      []ServerInfo                   `json:"servers,omitempty"`
	TLS          *TLSInfo                       `json:"tls"`
	IsKubernetes *bool                          `json:"is_kubernetes"`
	IsDocker     *bool                          `json:"is_docker"`
	Metrics      *RealtimeMetrics               `json:"metrics,omitempty"`
	TierConfigs  []TierConfig                   `json:"tier_configs,omitempty"`
	Pools        map[int]map[int]ErasureSetInfo `json:"pools,omitempty"`
}

type TLSInfo struct {
	TLSEnabled bool      `json:"tls_enabled"`
	Certs      []TLSCert `json:"certs,omitempty"`
}

type TLSCert struct {
	PubKeyAlgo    string    `json:"pub_key_algo"`
	SignatureAlgo string    `json:"signature_algo"`
	NotBefore     time.Time `json:"not_before"`
	NotAfter      time.Time `json:"not_after"`
	Checksum      string    `json:"checksum"`
}

// BucketQuotaDiagInfo represents usage and quota info for a single bucket.
type BucketQuotaDiagInfo struct {
	Bucket string `json:"bucket"`
	Quota  int64  `json:"quota"` // Quota in bytes
	Usage  int64  `json:"usage"` // Usage in bytes
}

// BucketQuotaDiag holds quota diagnostics for all buckets with quota.
type BucketQuotaDiag struct {
	Buckets []BucketQuotaDiagInfo `json:"buckets,omitempty"`
	Error   string                `json:"error,omitempty"`
}

// BucketLifecycleDiagInfo is the versioning, the noncurrent-version expiry and
// the version counts of a single versioned bucket.
type BucketLifecycleDiagInfo struct {
	Bucket              string `json:"bucket"`
	Versioning          string `json:"versioning"`
	HasNoncurrentExpiry bool   `json:"hasNoncurrentExpiry"`
	ObjectsCount        uint64 `json:"objectsCount"`
	VersionsCount       uint64 `json:"versionsCount"`
	DeleteMarkersCount  uint64 `json:"deleteMarkersCount"`
}

// BucketLifecycleDiag holds the lifecycle diagnostics of the versioned buckets.
type BucketLifecycleDiag struct {
	Buckets []BucketLifecycleDiagInfo `json:"buckets,omitempty"`
	Error   string                    `json:"error,omitempty"`
}

// ShardsHealthInfo holds the per drive count of objects that missing shards in that drive
type ShardsHealthInfo struct {
	Error string `json:"error,omitempty"`
	// (Pool, Set) => an array of failed writes count for each drive index
	FailedWrites map[string]map[string][]uint64 `json:"failed_writes,omitempty"`
}

// IAMPolicyDiag holds per-policy diagnostic findings.
type IAMPolicyDiag struct {
	UnsafeConditionKeys []string `json:"unsafe_condition_keys,omitempty"`
	// SystemNameConflict is set for a stored policy that holds a System
	// policy's name, which keeps that System policy from loading.
	SystemNameConflict bool `json:"system_name_conflict,omitempty"`
}

// IAMInfo carries IAM diagnostics. TotalPolicies is the count of policies
// inspected; FlaggedPolicies lists only those with at least one finding.
type IAMInfo struct {
	Error           string                   `json:"error,omitempty"`
	TotalPolicies   int                      `json:"total_policies,omitempty"`
	FlaggedPolicies map[string]IAMPolicyDiag `json:"flagged_policies,omitempty"`
}

// TablesHealthInfo carries cluster-wide aggregates of AIStor Tables
// maintenance. It holds no warehouse, namespace or table names. It is an AIStor
// extension.
type TablesHealthInfo struct {
	Error string `json:"error,omitempty"`

	// Warehouses counts every warehouse, and Namespaces and Tables those in
	// warehouses that configure a maintenance type: the most any maintenance
	// type's last full walk of the warehouse registry listed.
	Warehouses int64 `json:"warehouses,omitempty"`
	Namespaces int64 `json:"namespaces,omitempty"`
	Tables     int64 `json:"tables,omitempty"`

	// Maintenance maps a maintenance type to its work summed over all nodes.
	// The maintenance types are a small fixed set defined by the server; no
	// key comes from user data.
	Maintenance map[string]TableMaintenanceNode `json:"maintenance,omitempty"`

	// Work maps a maintenance type to its cumulative units of work, as in
	// TableMaintenanceJob.Work. Each type's counter names are a small fixed
	// set defined by the server; no key comes from user data.
	Work map[string]map[string]uint64 `json:"work,omitempty"`

	// Compaction is the compaction leader's backlog.
	Compaction *TableCompactionClusterBacklog `json:"compaction,omitempty"`

	// Jobs maps a maintenance type, one of the small fixed set defined by the
	// server, to its leader's cycle summary.
	Jobs map[string]TablesMaintenanceJobHealth `json:"jobs,omitempty"`

	Config *TablesMaintenanceConfig `json:"config,omitempty"`

	Sizes *TablesSizeTotals `json:"sizes,omitempty"`
}

// TablesSizeTotals sums the live file sizes of the measured tables, read from
// each table's current snapshot manifests. It is an AIStor extension.
type TablesSizeTotals struct {
	DataBytes   uint64 `json:"data_bytes,omitempty"`
	DeleteBytes uint64 `json:"delete_bytes,omitempty"`
	// DeleteFiles counts distinct delete file paths.
	DeleteFiles uint64 `json:"delete_files,omitempty"`
	// MetadataBytes covers metadata files, manifest lists, manifests and
	// statistics files.
	MetadataBytes uint64 `json:"metadata_bytes,omitempty"`

	// MeasuredTables plus UnmeasuredTables covers all tables outside the
	// system warehouse.
	MeasuredTables   int64 `json:"measured_tables,omitempty"`
	UnmeasuredTables int64 `json:"unmeasured_tables,omitempty"`
}

// TablesMaintenanceJobHealth summarizes one maintenance type's cycles, as its
// leader reports them. It is an AIStor extension.
type TablesMaintenanceJobHealth struct {
	// Cycles, LastCycleSecs and LastRun describe the reporting leader's
	// cycles, not necessarily the current leader's. Cycles counts those it
	// completed since it started, LastCycleSecs is how long the last one
	// took, and LastRun is when it completed.
	Cycles        uint64    `json:"cycles,omitempty"`
	LastCycleSecs float64   `json:"last_cycle_secs,omitempty"`
	LastRun       time.Time `json:"last_run,omitzero"`

	// Overdue is how far past their interval the due tables are, for types
	// other than compaction, whose backlog carries it.
	Overdue *TableMaintenanceOverdue `json:"overdue,omitempty"`
}

// TablesMaintenanceConfig is the table maintenance configuration in effect on
// the reporting node, environment overrides and defaults included, where
// MinioConfig holds only the stored "tables" subsystem settings. The throttle
// has no setting. It is an AIStor extension.
type TablesMaintenanceConfig struct {
	// Jobs maps a maintenance type, one of the small fixed set defined by the
	// server, to its configuration.
	Jobs map[string]TablesMaintenanceJobConfig `json:"jobs,omitempty"`

	PollIntervalSecs float64 `json:"poll_interval_secs,omitempty"`

	// ThrottleFactor scales each compaction I/O wait by the time the I/O
	// took, and ThrottleMaxSleepSecs caps one wait.
	ThrottleFactor       float64 `json:"throttle_factor,omitempty"`
	ThrottleMaxSleepSecs float64 `json:"throttle_max_sleep_secs,omitempty"`
}

// TablesMaintenanceJobConfig is one maintenance type's server-wide default.
// It is an AIStor extension.
type TablesMaintenanceJobConfig struct {
	Enabled      bool    `json:"enabled"`
	IntervalSecs float64 `json:"interval_secs,omitempty"`
}

// MinioHealthInfo - Includes MinIO confifuration information
type MinioHealthInfo struct {
	Error string `json:"error,omitempty"`

	Config          MinioConfig       `json:"config,omitempty"`
	Info            MinioInfo         `json:"info,omitempty"`
	Replication     *ReplDiagInfo     `json:"replication,omitempty"` // Deprecated May 2025
	ReplicationInfo *ReplDiagInfoV2   `json:"replication_info,omitempty"`
	ShardsHealth    *ShardsHealthInfo `json:"shards_health,omitempty"`
	IAMInfo         *IAMInfo          `json:"iam_info,omitempty"`
	Tables          *TablesHealthInfo `json:"tables,omitempty"`
}

// HealthInfo - MinIO cluster's health Info
type HealthInfo struct {
	Version string `json:"version"`
	Error   string `json:"error,omitempty"`

	TimeStamp time.Time       `json:"timestamp,omitempty"`
	Sys       SysInfo         `json:"sys,omitempty"`
	Minio     MinioHealthInfo `json:"minio,omitempty"`
}

func (info HealthInfo) String() string {
	data, err := json.Marshal(info)
	if err != nil {
		panic(err) // This never happens.
	}
	return string(data)
}

// JSON returns this structure as JSON formatted string.
func (info HealthInfo) JSON() string {
	data, err := json.MarshalIndent(info, " ", "    ")
	if err != nil {
		panic(err) // This never happens.
	}
	return string(data)
}

// GetError - returns error from the cluster health info
func (info HealthInfo) GetError() string {
	return info.Error
}

// GetStatus - returns status of the cluster health info
func (info HealthInfo) GetStatus() string {
	if info.Error != "" {
		return "error"
	}
	return "success"
}

// GetTimestamp - returns timestamp from the cluster health info
func (info HealthInfo) GetTimestamp() time.Time {
	return info.TimeStamp
}

// HealthDataType - Typed Health data types
type HealthDataType string

// HealthDataTypes
const (
	HealthDataTypeMinioInfo      HealthDataType = "minioinfo"
	HealthDataTypeMinioConfig    HealthDataType = "minioconfig"
	HealthDataTypeSysCPU         HealthDataType = "syscpu"
	HealthDataTypeSysDriveHw     HealthDataType = "sysdrivehw"
	HealthDataTypeSysOsInfo      HealthDataType = "sysosinfo"
	HealthDataTypeSysMem         HealthDataType = "sysmem"
	HealthDataTypeSysNet         HealthDataType = "sysnet"
	HealthDataTypeSysProcess     HealthDataType = "sysprocess"
	HealthDataTypeSysErrors      HealthDataType = "syserrors"
	HealthDataTypeSysServices    HealthDataType = "sysservices"
	HealthDataTypeSysConfig      HealthDataType = "sysconfig"
	HealthDataTypeSysProductInfo HealthDataType = "sysproductinfo"
	HealthDataTypeReplication    HealthDataType = "replication"
	HealthDataTypeShardsHealth   HealthDataType = "shardshealth"
	HealthDataTypeIAMInfo        HealthDataType = "iaminfo"
	HealthDataTypeTables         HealthDataType = "tables"
)

// HealthDataTypesMap - Map of Health datatypes
var HealthDataTypesMap = map[string]HealthDataType{
	"minioinfo":      HealthDataTypeMinioInfo,
	"minioconfig":    HealthDataTypeMinioConfig,
	"syscpu":         HealthDataTypeSysCPU,
	"sysdrivehw":     HealthDataTypeSysDriveHw,
	"sysosinfo":      HealthDataTypeSysOsInfo,
	"sysmem":         HealthDataTypeSysMem,
	"sysnet":         HealthDataTypeSysNet,
	"sysprocess":     HealthDataTypeSysProcess,
	"syserrors":      HealthDataTypeSysErrors,
	"sysservices":    HealthDataTypeSysServices,
	"sysconfig":      HealthDataTypeSysConfig,
	"sysproductinfo": HealthDataTypeSysProductInfo,
	"replication":    HealthDataTypeReplication,
	"shardshealth":   HealthDataTypeShardsHealth,
	"iaminfo":        HealthDataTypeIAMInfo,
	"tables":         HealthDataTypeTables,
}

// HealthDataTypesList - List of health datatypes
var HealthDataTypesList = []HealthDataType{
	HealthDataTypeMinioInfo,
	HealthDataTypeMinioConfig,
	HealthDataTypeSysCPU,
	HealthDataTypeSysDriveHw,
	HealthDataTypeSysOsInfo,
	HealthDataTypeSysMem,
	HealthDataTypeSysNet,
	HealthDataTypeSysProcess,
	HealthDataTypeSysErrors,
	HealthDataTypeSysServices,
	HealthDataTypeSysConfig,
	HealthDataTypeSysProductInfo,
	HealthDataTypeReplication,
	HealthDataTypeShardsHealth,
	HealthDataTypeIAMInfo,
	HealthDataTypeTables,
}

// HealthInfoVersionStruct - struct for health info version
type HealthInfoVersionStruct struct {
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

const (
	// HealthInfoFramesParam is the healthinfo query parameter that selects
	// what each streamed frame carries.
	HealthInfoFramesParam = "frames"
	// HealthInfoFramesDelta asks for frames that carry only the section
	// collected since the previous frame. Without it every frame carries
	// the whole report collected so far.
	HealthInfoFramesDelta = "delta"
)

func healthInfoQuery(types []HealthDataType, deadline time.Duration, anonymize string) url.Values {
	v := url.Values{}
	v.Set("deadline", deadline.Truncate(1*time.Second).String())
	v.Set("anonymize", anonymize)
	for _, d := range HealthDataTypesList { // Init all parameters to false.
		v.Set(string(d), "false")
	}
	for _, d := range types {
		v.Set(string(d), "true")
	}
	return v
}

// HealthInfoOpts selects what CollectHealthInfo asks the server for.
type HealthInfoOpts struct {
	Types []HealthDataType
	// Deadline bounds collection on the server. Under one second, the
	// server's default applies.
	Deadline  time.Duration
	Anonymize string
}

// CollectHealthInfo asks the server for a health report in delta frames,
// merges every frame into one HealthInfo and returns it.
//
// Each frame carries the whole current value of the sections it names, and
// between frames the server only adds to a section, so decoding every frame
// into the same HealthInfo yields the server's whole report. A server that
// ignores the request sends whole-report frames, which merge to the same
// result.
//
// onFrame, when non-nil, is called after each frame with the report so far.
// That report shares memory with the one still being decoded, so onFrame
// must not keep it, or anything in it, after it returns. When the stream
// breaks before the server ends it, CollectHealthInfo returns the partial
// report together with the error. A frame that does not decode into
// HealthInfo returns an empty report with the error instead, because
// decoding it may already have changed part of the report.
func (adm *AdminClient) CollectHealthInfo(ctx context.Context, opts HealthInfoOpts, onFrame func(HealthInfo)) (HealthInfo, error) {
	v := healthInfoQuery(opts.Types, opts.Deadline, opts.Anonymize)
	if opts.Deadline < time.Second {
		v.Del("deadline")
	}
	v.Set(HealthInfoFramesParam, HealthInfoFramesDelta)

	resp, err := adm.executeMethod(
		ctx, "GET", requestData{
			relPath:     adminAPIPrefix + "/healthinfo",
			queryValues: v,
		},
	)
	if err != nil {
		closeResponse(resp)
		return HealthInfo{}, err
	}
	// Close without draining: after a decode error the rest of the stream
	// can run until the server's deadline.
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return HealthInfo{}, httpRespToErrorResponse(resp)
	}

	var info HealthInfo
	decoder := json.NewDecoder(resp.Body)
	for frames := 0; ; frames++ {
		offset := decoder.InputOffset()
		if err = decoder.Decode(&info); err != nil {
			if frames == 0 {
				if errors.Is(err, io.EOF) {
					err = io.ErrUnexpectedEOF
				}
				return HealthInfo{}, err
			}
			// Decode moves the offset past a frame once it has read all of
			// it, before decoding it into info. An error after that point
			// came from decoding, which may have set some of info from this
			// frame next to stale values from earlier ones.
			if decoder.InputOffset() != offset {
				return HealthInfo{}, err
			}
			if errors.Is(err, io.EOF) {
				return info, nil
			}
			return info, err
		}
		if frames == 0 {
			if info.Error != "" {
				return HealthInfo{}, errors.New(info.Error)
			}
			if info.Version != HealthInfoVersion {
				return HealthInfo{}, fmt.Errorf("unsupported health info version %q", info.Version)
			}
		}
		if onFrame != nil {
			onFrame(info)
		}
	}
}

// ServerHealthInfo - Connect to a minio server and call Health Info Management API
// to fetch server's information represented by HealthInfo structure.
// Each frame after the version carries the whole report collected so far, so
// the last frame holds the whole report; CollectHealthInfo merges it for you.
func (adm *AdminClient) ServerHealthInfo(ctx context.Context, types []HealthDataType, deadline time.Duration, anonymize string) (*http.Response, string, error) {
	v := healthInfoQuery(types, deadline, anonymize)

	resp, err := adm.executeMethod(
		ctx, "GET", requestData{
			relPath:     adminAPIPrefix + "/healthinfo",
			queryValues: v,
		},
	)
	if err != nil {
		closeResponse(resp)
		return nil, "", err
	}

	if resp.StatusCode != http.StatusOK {
		return nil, "", httpRespToErrorResponse(resp)
	}

	decoder := json.NewDecoder(resp.Body)
	var version HealthInfoVersionStruct
	if err = decoder.Decode(&version); err != nil {
		closeResponse(resp)
		return nil, "", err
	}

	if version.Error != "" {
		closeResponse(resp)
		return nil, "", errors.New(version.Error)
	}

	switch version.Version {
	case "", HealthInfoVersion2, HealthInfoVersion:
	default:
		closeResponse(resp)
		return nil, "", errors.New("Upgrade Minio Client to support health info version " + version.Version)
	}

	// decoder reads ahead, so it can hold bytes belonging to the frames after
	// the version one. Callers decode those from resp.Body with a decoder of
	// their own, so the buffered remainder has to go back in front of the
	// stream; otherwise the next frame silently loses its prefix.
	body := resp.Body
	resp.Body = &closeWrapper{
		Reader: io.MultiReader(decoder.Buffered(), body),
		Closer: body,
	}

	return resp, version.Version, nil
}
