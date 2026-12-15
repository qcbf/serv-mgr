package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

type history struct {
	Step   int64   `json:"step"`
	Points []point `json:"points"`
}

// Keep at most an hour of high-resolution values. All older data is already
// aggregated on disk, bounding query cost even for 90-day views.
const recentCount = 3600 / 5

type ring struct {
	values      [recentCount]metrics
	head, count int
}

func (r *ring) push(v metrics) {
	r.values[r.head] = v
	r.head = (r.head + 1) % len(r.values)
	r.count = min(r.count+1, len(r.values))
}

func (m *monitor) history(ctx context.Context, from, to, limit int64) (history, error) {
	requested := (to-from)/(limit-1) + 1
	width := int64(60)
	for _, v := range widths {
		if requested >= v {
			width = v
		}
	}
	step := (requested + width - 1) / width * width
	if requested < 60 {
		step = (requested + 4) / 5 * 5
	}
	// Unix-aligned, stable buckets. Do not invent zeroes over collection gaps.
	bins := make([]point, (to/step)-(from/step)+1)
	result := history{Step: step, Points: bins[:0]}
	add := func(p point) {
		if p.TS < from || p.TS > to {
			return
		}
		dst := &bins[p.TS/step-from/step]
		dst.TS = max(from, p.TS/step*step)
		dst.merge(p)
	}
	// Copying peaks before opening a database cursor avoids gaps if a flush
	// runs concurrently. Merging an overlapping row does not change its maxima.
	until := to
	m.mu.RLock()
	if step < 60 && m.recent.count != 0 {
		start := (m.recent.head + recentCount - m.recent.count) % recentCount
		first := m.recent.values[start].TS
		until = min(to, first/60*60-1)
		for i := 0; i < m.recent.count; i++ {
			add(asPoint(m.recent.values[(start+i)%recentCount]))
		}
	}
	for i := range m.pending {
		p := m.pending[i].point
		if p.TS <= until {
			add(p)
		}
	}
	m.mu.RUnlock()
	// Never include a full 3-hour rollup for a partial bucket at either edge.
	if until >= from {
		start := (from + width - 1) / width * width
		end := (until + 1) / width * width
		if width == 60 || end <= start {
			if err := m.peaks(ctx, 60, from, until, add); err != nil {
				return result, err
			}
		} else {
			for _, part := range [][3]int64{{60, from, start - 1}, {width, start, end - 1}, {60, end, until}} {
				if part[1] <= part[2] {
					if err := m.peaks(ctx, part[0], part[1], part[2], add); err != nil {
						return result, err
					}
				}
			}
		}
	}
	for _, p := range bins {
		if p.CPUAt != 0 {
			result.Points = append(result.Points, p)
		}
	}
	return result, nil
}

func (m *monitor) peaks(ctx context.Context, width, from, to int64, add func(point)) error {
	rows, err := m.db.QueryContext(ctx, `SELECT ts,load,cpu,memory,disk,rx,tx,rd,wr,cpu_at,mem_at,io_at,io_peak
		FROM monitor_peaks WHERE width=? AND ts BETWEEN ? AND ? ORDER BY ts`, width, from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p point
		if err := rows.Scan(&p.TS, &p.Load, &p.CPU, &p.Memory, &p.Disk, &p.RX, &p.TX,
			&p.Read, &p.Write, &p.CPUAt, &p.MemoryAt, &p.IOAt, &p.ioPeak); err != nil {
			return err
		}
		add(p)
	}
	return rows.Err()
}

func (m *monitor) nearest(ctx context.Context, at int64) (*snapshot, error) {
	var best *snapshot
	m.mu.RLock()
	distance := int64(m.cfg.SnapshotMinutes)*60 + 1
	consider := func(s snapshot) {
		d := max(s.TS-at, at-s.TS)
		if d < distance || (d == distance && best != nil && s.TS < best.TS) {
			best, distance = &s, d
		}
	}
	for i := range m.pending {
		for _, s := range m.pending[i].snapshots() {
			consider(s)
		}
	}
	if m.current.Supported && m.current.Top.TS == at {
		consider(m.current.Top)
	}
	m.mu.RUnlock()
	// Two index seeks instead of sorting all rows by abs(ts-at).
	for _, stmt := range []string{
		"SELECT data FROM monitor_top WHERE ts<=? ORDER BY ts DESC LIMIT 1",
		"SELECT data FROM monitor_top WHERE ts>? ORDER BY ts LIMIT 1",
	} {
		if distance == 0 {
			break
		}
		var data []byte
		err := m.db.QueryRowContext(ctx, stmt, at).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var s snapshot
		if err := json.Unmarshal(data, &s); err != nil {
			return nil, err
		}
		consider(s)
	}
	return best, nil
}

func (m *monitor) recentOOM(now int64) []oom {
	events := m.current.OOM
	cutoff := m.cfg.cutoff(now)
	for len(events) > 0 && events[len(events)-1].TS < cutoff {
		events = events[:len(events)-1]
	}
	return events
}
