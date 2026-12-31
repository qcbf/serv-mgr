package monitor

import (
	"math"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

type counters struct {
	total, idle int64
}

type baseline struct {
	Boot    string
	Network map[string]transfer
	OOM     *int64
}

type reading struct {
	status
	netDelta transfer
	oomKills int64
}

type collector struct {
	proc, sys, distribution string
	before                  baseline
	lastTime                time.Time
	lastUptimeTicks         int64
	lastCPU                 counters
	lastDisk                map[string]transfer
	prev, next              map[int]processCounters
}

func read(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}

func number(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

func decimal(s string) float64 {
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0
	}
	return n
}

func percent(n, d int64) float64 {
	if d <= 0 || n <= 0 {
		return 0
	}
	return min(100, math.Round(float64(n)*10000/float64(d))/100)
}

func rate(v int64, elapsed float64) int64 {
	if elapsed <= 0 || v <= 0 {
		return 0
	}
	return int64(math.Round(float64(v) / elapsed))
}

func cpuTicks(stat string) counters {
	line, _, _ := strings.Cut(stat, "\n")
	fields := strings.Fields(line)
	if len(fields) < 6 || fields[0] != "cpu" {
		return counters{}
	}
	// Linux already includes guest and guest_nice in user and nice.
	var c counters
	for _, f := range fields[1:min(len(fields), 9)] {
		c.total += number(f)
	}
	c.idle = number(fields[4]) + number(fields[5])
	return c
}

func memory(info string, s *status) {
	var free, buffers, shmem, swapFree int64
	hasAvailable := false
	for line := range strings.Lines(info) {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
		n := number(value) * 1024
		switch key {
		case "MemTotal":
			s.Mem.Total = n
		case "MemAvailable":
			s.Mem.Available, hasAvailable = n, true
		case "MemFree":
			free = n
		case "Buffers":
			buffers = n
		case "Cached", "SReclaimable":
			s.Mem.Cached += n
		case "Shmem":
			shmem = n
		case "SwapTotal":
			s.Mem.SwapTotal = n
		case "SwapFree":
			swapFree = n
		}
	}
	s.Mem.Cached = max(0, s.Mem.Cached-shmem)
	if !hasAvailable {
		s.Mem.Available = min(s.Mem.Total, free+buffers+s.Mem.Cached)
	}
	s.Mem.SwapUsed = max(0, s.Mem.SwapTotal-swapFree)
	s.Current.Memory = percent(s.Mem.Total-s.Mem.Available, s.Mem.Total)
}

func pressure(info string) *float64 {
	line, _, _ := strings.Cut(info, "\n")
	f := strings.Fields(line)
	if len(f) < 2 || f[0] != "some" || !strings.HasPrefix(f[1], "avg10=") {
		return nil
	}
	v := decimal(strings.TrimPrefix(f[1], "avg10="))
	return &v
}

func oomCount(vmstat string) *int64 {
	for line := range strings.Lines(vmstat) {
		if v, ok := strings.CutPrefix(line, "oom_kill "); ok {
			n := number(strings.TrimSpace(v))
			return &n
		}
	}
	return nil
}

func network(devices string, selected string) (map[string]transfer, []string) {
	result := make(map[string]transfer)
	names := []string{}
	for line := range strings.Lines(devices) {
		id, counters, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name := strings.TrimSpace(id)
		f := strings.Fields(counters)
		if name == "" || len(f) < 9 {
			continue
		}
		names = append(names, name)
		if selected == "" {
			if !autoInterface(name) {
				continue
			}
		} else if selected != name {
			continue
		}
		result[name] = transfer{number(f[0]), number(f[8])}
	}
	sort.Strings(names)
	return result, names
}

func autoInterface(name string) bool {
	if name == "lo" {
		return false
	}
	for _, prefix := range []string{
		"veth", "docker", "br-", "virbr", "cni", "flannel", "cali", "kube-", "lxc",
		"tun", "tap", "tailscale", "wg", "zt", "dummy", "vxlan", "vnet",
	} {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	return true
}

// Diff counters separately. Hotplug, resets, and switching NICs must not
// produce a single giant spike in either the chart or the monthly bill.
func delta(old, now map[string]transfer) transfer {
	var t transfer
	for name, curr := range now {
		if prev, ok := old[name]; ok {
			t.RX += max(0, curr.RX-prev.RX)
			t.TX += max(0, curr.TX-prev.TX)
		}
	}
	return t
}

func (c *collector) disk(stats string) map[string]transfer {
	devices := make(map[string]transfer)
	for line := range strings.Lines(stats) {
		f := strings.Fields(line)
		if len(f) < 10 {
			continue
		}
		name := f[2]
		// Count whole disks without their partitions or stacked logical devices.
		if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") ||
			strings.HasPrefix(name, "zram") || strings.HasPrefix(name, "dm-") ||
			strings.HasPrefix(name, "md") || strings.HasPrefix(name, "sr") {
			continue
		}
		if _, err := os.Stat(c.sys + "/block/" + name); err != nil {
			continue
		}
		devices[name] = transfer{number(f[5]) * 512, number(f[9]) * 512}
	}
	return devices
}

func distro() string {
	for line := range strings.Lines(read("/etc/os-release")) {
		if name, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			return strings.Trim(strings.TrimSpace(name), `"'`)
		}
	}
	return runtime.GOOS
}

func (c *collector) sample(now time.Time, selected string) reading {
	var r reading
	r.Host, _ = os.Hostname()
	r.OS, r.Kernel = c.distribution, read(c.proc+"/sys/kernel/osrelease")
	r.Cores, r.Supported = runtime.NumCPU(), true
	r.Current.TS = now.Unix()
	uptime, _, _ := strings.Cut(read(c.proc+"/uptime"), " ")
	seconds := decimal(uptime)
	r.Uptime = int64(seconds)
	if f := strings.Fields(read(c.proc + "/loadavg")); len(f) >= 3 {
		r.Current.Load, r.Current.Load5, r.Current.Load15 = decimal(f[0]), decimal(f[1]), decimal(f[2])
	}
	memory(read(c.proc+"/meminfo"), &r.status)
	r.Storage.Total, r.Storage.Used = rootStorage()
	r.Current.Disk = percent(r.Storage.Used, r.Storage.Total)
	r.PSI.CPU = pressure(read(c.proc + "/pressure/cpu"))
	r.PSI.Memory = pressure(read(c.proc + "/pressure/memory"))
	r.PSI.IO = pressure(read(c.proc + "/pressure/io"))

	ticks := cpuTicks(read(c.proc + "/stat"))
	devices := c.disk(read(c.proc + "/diskstats"))
	var b baseline
	b.Boot = read(c.proc + "/sys/kernel/random/boot_id")
	b.Network, r.Interfaces = network(read(c.proc+"/net/dev"), selected)
	b.OOM = oomCount(read(c.proc + "/vmstat"))
	if !c.lastTime.IsZero() || (b.Boot != "" && b.Boot == c.before.Boot) {
		r.netDelta = delta(c.before.Network, b.Network)
		if b.OOM != nil && c.before.OOM != nil {
			r.oomKills = max(0, *b.OOM-*c.before.OOM)
		}
	}
	elapsed := now.Sub(c.lastTime).Seconds()
	var duration int64
	if !c.lastTime.IsZero() {
		if c.lastCPU.total > 0 && ticks.total > c.lastCPU.total {
			duration = ticks.total - c.lastCPU.total
			r.Current.CPU = percent(duration-(ticks.idle-c.lastCPU.idle), duration)
		}
		r.Current.RX, r.Current.TX = rate(r.netDelta.RX, elapsed), rate(r.netDelta.TX, elapsed)
		io := delta(c.lastDisk, devices)
		r.Current.Read, r.Current.Write = rate(io.RX, elapsed), rate(io.TX, elapsed)
	}
	r.Top = c.processes(r.Current.TS, duration, elapsed)
	r.Processes = len(c.prev)
	// Linux x86 exports /proc/<pid>/stat start times in USER_HZ (100 Hz).
	c.lastUptimeTicks = int64(math.Round(seconds * 100))
	c.lastTime, c.lastCPU, c.lastDisk, c.before = now, ticks, devices, b
	return r
}
