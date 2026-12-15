// Package monitor collects host metrics. The request path never scans /proc.
package monitor

import (
	"math"
	"time"
)

type settings struct {
	RetentionDays   int     `json:"retentionDays"`
	CPUThreshold    int     `json:"cpuThreshold"`
	MemoryThreshold int     `json:"memoryThreshold"`
	IOThreshold     int     `json:"ioThreshold"`
	ResetDay        int     `json:"resetDay"`
	QuotaGiB        float64 `json:"quotaGiB"`
	Interface       string  `json:"interface"`
	SnapshotMinutes int     `json:"snapshotMinutes"`
}

var defaults = settings{
	RetentionDays: 14, CPUThreshold: 85, MemoryThreshold: 90,
	IOThreshold: 20, ResetDay: 1, SnapshotMinutes: 15,
}

func (s settings) valid() bool {
	return s.RetentionDays >= 0 && s.RetentionDays <= math.MaxInt64/86400 &&
		s.CPUThreshold >= 0 && s.CPUThreshold <= 100 && s.MemoryThreshold >= 0 && s.MemoryThreshold <= 100 &&
		s.IOThreshold >= 0 && s.IOThreshold <= math.MaxInt64>>20 &&
		s.ResetDay >= 1 && s.ResetDay <= 31 && s.QuotaGiB >= 0 && s.QuotaGiB < (1<<33) &&
		s.SnapshotMinutes >= 0 && s.SnapshotMinutes <= math.MaxInt64/60
}

func (s settings) cutoff(now int64) int64 {
	if s.RetentionDays == 0 {
		return 0
	}
	return max(0, now-int64(s.RetentionDays)*86400)
}

type metrics struct {
	TS     int64   `json:"ts"`
	Load   float64 `json:"load"`
	CPU    float64 `json:"cpu"`
	Memory float64 `json:"memory"`
	Disk   float64 `json:"disk"`
	RX     int64   `json:"rx"`
	TX     int64   `json:"tx"`
	Read   int64   `json:"read"`
	Write  int64   `json:"write"`
}

type point struct {
	metrics
	CPUAt    int64 `json:"cpuAt"`
	MemoryAt int64 `json:"memoryAt"`
	IOAt     int64 `json:"ioAt"`
	ioPeak   int64
}

func asPoint(m metrics) point {
	return point{m, m.TS, m.TS, m.TS, m.Read + m.Write}
}

// Keep the original timestamps so a bucket spanning multiple hours still
// points at the exact process sample that accompanied an unusual peak.
func (p *point) merge(q point) {
	if p.CPUAt == 0 || q.CPU > p.CPU {
		p.CPU, p.CPUAt = q.CPU, q.CPUAt
	}
	if p.MemoryAt == 0 || q.Memory > p.Memory {
		p.Memory, p.MemoryAt = q.Memory, q.MemoryAt
	}
	if p.IOAt == 0 || q.ioPeak > p.ioPeak {
		p.ioPeak, p.IOAt = q.ioPeak, q.IOAt
	}
	p.Disk = max(p.Disk, q.Disk)
	p.Load = max(p.Load, q.Load)
	p.RX = max(p.RX, q.RX)
	p.TX = max(p.TX, q.TX)
	p.Read = max(p.Read, q.Read)
	p.Write = max(p.Write, q.Write)
}

type process struct {
	PID   int     `json:"pid"`
	Name  string  `json:"name"`
	CPU   float64 `json:"cpu"`
	RSS   int64   `json:"rss"`
	Read  int64   `json:"read"`
	Write int64   `json:"write"`
}

type snapshot struct {
	TS     int64     `json:"ts"`
	Reason string    `json:"reason"`
	CPU    []process `json:"cpu"`
	Memory []process `json:"memory"`
	IO     []process `json:"io"`
}

func live(ts int64) snapshot {
	return snapshot{ts, "live", make([]process, 0, 5), make([]process, 0, 5), make([]process, 0, 5)}
}

type oom struct {
	TS    int64 `json:"ts"`
	Count int64 `json:"count"`
}

type status struct {
	Supported  bool     `json:"supported"`
	Host       string   `json:"host"`
	OS         string   `json:"os"`
	Kernel     string   `json:"kernel"`
	Cores      int      `json:"cores"`
	Processes  int      `json:"processes"`
	Uptime     int64    `json:"uptime"`
	Interfaces []string `json:"interfaces"`
	Current    struct {
		metrics
		Load5  float64 `json:"load5"`
		Load15 float64 `json:"load15"`
	} `json:"current"`
	Mem struct {
		Total     int64 `json:"total"`
		Available int64 `json:"available"`
		Cached    int64 `json:"cached"`
		SwapTotal int64 `json:"swapTotal"`
		SwapUsed  int64 `json:"swapUsed"`
	} `json:"mem"`
	Storage struct {
		Total int64 `json:"total"`
		Used  int64 `json:"used"`
	} `json:"storage"`
	PSI struct {
		CPU    *float64 `json:"cpu"`
		Memory *float64 `json:"memory"`
		IO     *float64 `json:"io"`
	} `json:"psi"`
	OOM     []oom    `json:"oom"`
	Traffic traffic  `json:"traffic"`
	Top     snapshot `json:"top"`
}

type transfer struct {
	RX int64 `json:"rx"`
	TX int64 `json:"tx"`
}

func (t transfer) plus(v transfer) transfer {
	return transfer{t.RX + v.RX, t.TX + v.TX}
}

type traffic struct {
	Today     transfer `json:"today"`
	Yesterday transfer `json:"yesterday"`
	Month     transfer `json:"month"`
	Start     int64    `json:"start"`
	FirstDay  string   `json:"firstDay"`
	LastDay   string   `json:"lastDay"`
	End       int64    `json:"end"`
	Forecast  int64    `json:"forecast"`
	Quota     int64    `json:"quota"`
	Alert     bool     `json:"alert"`
}

// A reset day of 31 means the last day of a shorter month as well.
func billingPeriod(now time.Time, reset int) (time.Time, time.Time) {
	month := func(offset time.Month) time.Time {
		y, m, _ := now.Date()
		last := time.Date(y, m+offset+1, 0, 0, 0, 0, 0, now.Location())
		return time.Date(y, m+offset, min(reset, last.Day()), 0, 0, 0, 0, now.Location())
	}
	if now.Before(month(0)) {
		return month(-1), month(0)
	}
	return month(0), month(1)
}

func report(now time.Time, s settings, days map[string]transfer) traffic {
	start, end := billingPeriod(now, s.ResetDay)
	today, first := now.Format(time.DateOnly), start.Format(time.DateOnly)
	t := traffic{
		FirstDay: start.Format("01/02"), LastDay: end.AddDate(0, 0, -1).Format("01/02"),
		Start: start.Unix(), End: end.Unix(), Quota: int64(s.QuotaGiB * (1 << 30)),
		Today: days[today], Yesterday: days[now.AddDate(0, 0, -1).Format(time.DateOnly)],
	}
	for date, d := range days {
		if date >= first && date <= today {
			t.Month = t.Month.plus(d)
		}
	}
	used := t.Month.RX + t.Month.TX
	t.Alert = t.Quota > 0 && used >= t.Quota
	t.Forecast = max(used, int64(float64(used)*end.Sub(start).Seconds()/max(60, now.Sub(start).Seconds())))
	return t
}
