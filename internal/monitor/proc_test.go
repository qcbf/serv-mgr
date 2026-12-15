package monitor

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func statLine(ticks, start, rss int) string {
	f := strings.Fields("1 (awk) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22")
	f[1], f[13], f[14], f[21], f[23] = "(awk ) cmd)", strconv.Itoa(ticks), "0", strconv.Itoa(start), strconv.Itoa(rss)
	return strings.Join(f, " ")
}

func TestProcSamples(t *testing.T) {
	root := t.TempDir()
	c := collector{proc: root + "/proc", sys: root + "/sys", distribution: "Linux test"}
	fixture(t, c.sys, "block/sda/dev", "8:0")
	fixture(t, c.proc, "sys/kernel/random/boot_id", "same")
	fixture(t, c.proc, "uptime", "12345.67 200")
	fixture(t, c.proc, "loadavg", "1.4 0.9 0.3 4/5 6")
	fixture(t, c.proc, "stat", "cpu 25 1 24 150 10 0 0 0 30 0\n")
	fixture(t, c.proc, "diskstats", "8 0 sda 1 2 10 4 5 6 20 8\n8 1 sda1 1 2 10 4 5 6 20 8")
	fixture(t, c.proc, "pressure/memory", "some avg10=2.13 avg60=1.06 avg300=0.10 total=1200")
	fixture(t, c.proc, "vmstat", "pgfree 50\noom_kill 4")
	fixture(t, c.proc, "meminfo", "MemTotal: 512000 kB\nMemAvailable: 128000 kB\nCached: 1000 kB\nShmem: 200 kB\nSReclaimable: 50 kB\nSwapTotal: 1024 kB\nSwapFree: 100 kB\n")
	fixture(t, c.proc, "net/dev", "eth0: 50 1 2 3 4 5 6 7 100 9\nveth123: 5 1 2 3 4 5 6 7 9 9")
	fixture(t, c.proc, "123/stat", statLine(40, 20, 80))
	fixture(t, c.proc, "123/io", "read_bytes: 10\nwrite_bytes: 20\n")
	ts := time.Unix(1800000000, 0)
	r := c.sample(ts, "")
	if r.Uptime != 12345 || r.Current.Load != 1.4 || r.Current.Memory != 75 ||
		r.Mem.Cached != 850*1024 || r.Mem.SwapUsed != 924*1024 ||
		r.PSI.CPU != nil || r.PSI.Memory == nil || *r.PSI.Memory != 2.13 {
		t.Fatalf("bad memory/load data %+v", r)
	}
	if r.oomKills != 0 || r.Current.RX != 0 || len(r.Top.CPU) != 0 ||
		len(r.Top.Memory) != 1 || r.Top.Memory[0].RSS != int64(os.Getpagesize())*80 {
		t.Fatalf("bad first sample %+v", r)
	}
	fixture(t, c.proc, "stat", "cpu 125 1 24 240 20 0 0 0 130 0\n")
	fixture(t, c.proc, "diskstats", "8 0 sda 1 2 20 4 5 6 40 8\n8 1 sda1 1 2 20 4 5 6 40 8")
	fixture(t, c.proc, "vmstat", "oom_kill 6")
	fixture(t, c.proc, "net/dev", "eth0: 150 1 2 3 4 5 6 7 300 9\nveth123: 1000 1 2 3 4 5 6 7 900 9")
	fixture(t, c.proc, "123/stat", statLine(90, 20, 100))
	fixture(t, c.proc, "123/io", "read_bytes: 110\nwrite_bytes: 270\n")
	r = c.sample(ts.Add(5*time.Second), "")
	if r.oomKills != 2 || r.Current.CPU != 50 || r.Current.Read != 1024 || r.Current.Write != 2048 ||
		r.Current.RX != 20 || r.Current.TX != 40 || r.netDelta != (transfer{100, 200}) {
		t.Fatalf("bad counters %+v", r)
	}
	if len(r.Top.CPU) != 1 || r.Top.CPU[0].CPU != 25 || r.Top.CPU[0].Name != "awk ) cmd" ||
		len(r.Top.IO) != 1 || r.Top.IO[0].Read != 20 || r.Top.IO[0].Write != 50 {
		t.Fatalf("bad process deltas %+v", r.Top)
	}
	// PID reuse and a network device counter reset.
	fixture(t, c.proc, "123/stat", statLine(200, 30, 50))
	fixture(t, c.proc, "123/io", "read_bytes: 999\nwrite_bytes: 999\n")
	fixture(t, c.proc, "stat", "cpu 225 1 24 340 20 0 0 0 130 0")
	fixture(t, c.proc, "net/dev", "eth0: 5 1 2 3 4 5 6 7 10 9")
	r = c.sample(ts.Add(10*time.Second), "")
	if len(r.Top.CPU) != 0 || len(r.Top.IO) != 0 || r.netDelta != (transfer{}) {
		t.Fatalf("reused pid or reset counted %+v", r)
	}
	fixture(t, c.proc, "456/stat", statLine(100, 1234570, 100))
	fixture(t, c.proc, "456/io", "read_bytes: 40\nwrite_bytes: 80\n")
	fixture(t, c.proc, "stat", "cpu 325 1 24 440 20 0 0 0 130 0")
	r = c.sample(ts.Add(15*time.Second), "")
	if len(r.Top.CPU) != 1 || r.Top.CPU[0].PID != 456 || r.Top.CPU[0].CPU != 50 ||
		len(r.Top.IO) != 1 || r.Top.IO[0].Write != 16 {
		t.Fatalf("missed new process %+v", r.Top)
	}
}

func TestTopFive(t *testing.T) {
	list := live(1).CPU
	for i := 1; i <= 10; i++ {
		list = rank(list, process{PID: i, CPU: float64(i)}, func(p process) float64 { return p.CPU })
	}
	if len(list) != 5 || list[0].PID != 10 || list[4].PID != 6 {
		t.Fatal(list)
	}
}

func TestNetworkAndBilling(t *testing.T) {
	var b strings.Builder
	for _, name := range []string{"eth0", "docker0", "vethabc", "lo", "br-test", "tun0"} {
		fmt.Fprintf(&b, " %s: 50 1 2 3 4 5 6 7 100 9\n", name)
	}
	n, all := network(b.String(), "")
	if len(all) != 6 || len(n) != 1 || n["eth0"].RX != 50 {
		t.Fatal(n, all)
	}
	n, _ = network(b.String(), "tun0")
	if len(n) != 1 || n["tun0"].TX != 100 {
		t.Fatal(n)
	}
	s := defaults
	s.QuotaGiB, s.ResetDay = 1, 31
	now := time.Date(2024, 3, 1, 12, 0, 0, 0, time.UTC)
	days := map[string]transfer{
		"2024-02-28": {100, 200}, "2024-02-29": {1 << 29, 0}, "2024-03-01": {0, 1 << 29},
	}
	got := report(now, s, days)
	if !got.Alert || got.Month.RX != 1<<29 || got.Yesterday.RX != 1<<29 || got.Today.TX != 1<<29 ||
		got.Start != time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC).Unix() || got.End != time.Date(2024, 3, 31, 0, 0, 0, 0, time.UTC).Unix() ||
		got.Forecast != int64(31)*(1<<30)*2/3 {
		t.Fatalf("bad bill %+v", got)
	}
}
