package collector

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/net"
	"github.com/shirou/gopsutil/v3/process"
)

type ProcInfo struct {
	PID    int32   `json:"pid"`
	Name   string  `json:"name"`
	CPUPct float64 `json:"cpu_pct"`
	MemPct float32 `json:"mem_pct"`
}

type DeviceMetric struct {
	Available bool     `json:"available"`
	Name      string   `json:"name"`
	UtilPct   *float64 `json:"util_pct,omitempty"`
	MemPct    *float64 `json:"mem_pct,omitempty"`
	Note      string   `json:"note,omitempty"`
}

type Snapshot struct {
	Timestamp   time.Time    `json:"timestamp"`
	CPUCores    int          `json:"cpu_cores"`
	CPUThreads  int          `json:"cpu_threads"`
	DiskUsedPct float64      `json:"disk_used_pct"`
	CPUUsedPct  float64      `json:"cpu_used_pct"`
	RAMUsedPct  float64      `json:"ram_used_pct"`
	DownKBps    float64      `json:"down_kbps"`
	UpKBps      float64      `json:"up_kbps"`
	GPU         DeviceMetric `json:"gpu"`
	NPU         DeviceMetric `json:"npu"`
	TopProcs    []ProcInfo   `json:"top_procs"`
}

type Collector struct {
	mu       sync.Mutex
	lastRecv uint64
	lastSent uint64
	lastTime time.Time
	hasBase  bool
}

func New() *Collector {
	c := &Collector{}
	if ioCounters, err := net.IOCounters(false); err == nil && len(ioCounters) > 0 {
		c.lastRecv = ioCounters[0].BytesRecv
		c.lastSent = ioCounters[0].BytesSent
		c.lastTime = time.Now()
		c.hasBase = true
	}
	return c
}

func (c *Collector) Collect() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	snap := Snapshot{Timestamp: now}

	if cores, err := cpu.Counts(false); err == nil {
		snap.CPUCores = cores
	}
	if threads, err := cpu.Counts(true); err == nil {
		snap.CPUThreads = threads
	}
	if d, err := disk.Usage("/"); err == nil {
		snap.DiskUsedPct = d.UsedPercent
	}
	if cp, err := cpu.Percent(0, false); err == nil && len(cp) > 0 {
		snap.CPUUsedPct = cp[0]
	}
	if m, err := mem.VirtualMemory(); err == nil {
		snap.RAMUsedPct = m.UsedPercent
	}

	if ioCounters, err := net.IOCounters(false); err == nil && len(ioCounters) > 0 {
		recv := ioCounters[0].BytesRecv
		sent := ioCounters[0].BytesSent
		if c.hasBase {
			dt := now.Sub(c.lastTime).Seconds()
			if dt > 0 && recv >= c.lastRecv && sent >= c.lastSent {
				snap.DownKBps = float64(recv-c.lastRecv) / 1024.0 / dt
				snap.UpKBps = float64(sent-c.lastSent) / 1024.0 / dt
			}
		}
		c.lastRecv, c.lastSent, c.lastTime, c.hasBase = recv, sent, now, true
	}

	snap.GPU = collectGPU()
	snap.NPU = collectNPU()

	if procs, err := process.Processes(); err == nil {
		var list []ProcInfo
		for _, p := range procs {
			name, err1 := p.Name()
			memPct, err2 := p.MemoryPercent()
			if err1 == nil && err2 == nil {
				cpuPct, err3 := p.CPUPercent()
				if err3 != nil {
					cpuPct = 0
				}
				list = append(list, ProcInfo{
					PID:    p.Pid,
					Name:   name,
					CPUPct: cpuPct,
					MemPct: memPct,
				})
			}
		}
		sort.Slice(list, func(i, j int) bool {
			return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
		})
		snap.TopProcs = list
	}

	return snap
}

func collectGPU() DeviceMetric {
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()

	if _, err := exec.LookPath("nvidia-smi"); err == nil {
		cmd := exec.CommandContext(ctx, "nvidia-smi",
			"--query-gpu=name,utilization.gpu,memory.used,memory.total",
			"--format=csv,noheader,nounits")
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err == nil {
			line := strings.TrimSpace(strings.Split(out.String(), "\n")[0])
			parts := strings.Split(line, ",")
			if len(parts) >= 4 {
				name := strings.TrimSpace(parts[0])
				util, errU := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
				used, errM1 := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
				tot, errM2 := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
				dm := DeviceMetric{Available: true, Name: name}
				if errU == nil {
					dm.UtilPct = &util
				}
				if errM1 == nil && errM2 == nil && tot > 0 {
					mem := (used / tot) * 100
					dm.MemPct = &mem
				}
				return dm
			}
		}
	}

	cards, _ := filepath.Glob("/sys/class/drm/card[0-9]/device")
	for _, dev := range cards {
		if _, err := os.Stat(filepath.Join(dev, "boot_vga")); err == nil || len(cards) == 1 {
			name := "DRM GPU"
			if b, err := os.ReadFile(filepath.Join(dev, "uevent")); err == nil {
				for _, l := range strings.Split(string(b), "\n") {
					if strings.HasPrefix(l, "PCI_ID=") {
						name = "GPU (" + strings.TrimPrefix(l, "PCI_ID=") + ")"
					}
				}
			}
			dm := DeviceMetric{Available: true, Name: name, Note: "Utilisasi detail tidak terekspos"}
			if b, err := os.ReadFile(filepath.Join(dev, "gpu_busy_percent")); err == nil {
				if v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64); err == nil {
					dm.UtilPct = &v
					dm.Note = ""
				}
			}
			return dm
		}
	}

	return DeviceMetric{Available: false, Name: "Tidak terdeteksi", Note: "Tidak ada GPU/driver terbaca"}
}

func collectNPU() DeviceMetric {
	patterns := []string{
		"/sys/class/accel/accel*",
		"/sys/devices/platform/*npu*",
		"/sys/bus/pci/devices/*/npu*",
	}
	for _, pat := range patterns {
		matches, _ := filepath.Glob(pat)
		if len(matches) > 0 {
			name := filepath.Base(matches[0])
			dm := DeviceMetric{Available: true, Name: name, Note: "Telemetry NPU terbatas"}
			for _, sub := range []string{"utilization", "busy_percent", "load"} {
				if b, err := os.ReadFile(filepath.Join(matches[0], sub)); err == nil {
					if v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64); err == nil {
						dm.UtilPct = &v
						dm.Note = ""
						break
					}
				}
			}
			return dm
		}
	}
	return DeviceMetric{Available: false, Name: "N/A", Note: "Perangkat NPU tidak terdeteksi"}
}