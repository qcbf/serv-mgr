package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const schema = `
CREATE TABLE IF NOT EXISTS monitor_state (
  name TEXT PRIMARY KEY, data BLOB NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS monitor_traffic (
  day TEXT PRIMARY KEY, rx INTEGER NOT NULL, tx INTEGER NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS monitor_oom (
  ts INTEGER PRIMARY KEY, kills INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS monitor_top (
  ts INTEGER PRIMARY KEY, data BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS monitor_peaks (
  width INTEGER NOT NULL, ts INTEGER NOT NULL,
  load REAL, cpu REAL, memory REAL, disk REAL,
  rx INTEGER, tx INTEGER, rd INTEGER, wr INTEGER,
  cpu_at INTEGER, mem_at INTEGER, io_at INTEGER, io_peak INTEGER,
  PRIMARY KEY (width,ts)
) WITHOUT ROWID;`

// Update all resolutions in the same transaction as the traffic baseline.
// The upsert handles a service restart halfway through a minute.
const writePeak = `
INSERT INTO monitor_peaks VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT (width,ts) DO UPDATE SET
  load=max(load,excluded.load), disk=max(disk,excluded.disk),
  rx=max(rx,excluded.rx), tx=max(tx,excluded.tx),
  rd=max(rd,excluded.rd), wr=max(wr,excluded.wr),
  cpu_at=CASE WHEN excluded.cpu>cpu THEN excluded.cpu_at ELSE cpu_at END,
  mem_at=CASE WHEN excluded.memory>memory THEN excluded.mem_at ELSE mem_at END,
  io_at=CASE WHEN excluded.io_peak>io_peak THEN excluded.io_at ELSE io_at END,
  cpu=max(cpu,excluded.cpu), memory=max(memory,excluded.memory),
  io_peak=max(io_peak,excluded.io_peak)`

const saveState = "INSERT OR REPLACE INTO monitor_state(name,data) VALUES (?,?)"

var widths = [...]int64{60, 900, 10800}

func (m *monitor) restore(ctx context.Context) error {
	if _, err := m.db.ExecContext(ctx, schema); err != nil {
		return err
	}
	m.cfg = defaults
	for key, dst := range map[string]any{"config": &m.cfg, "baseline": &m.before} {
		var data []byte
		err := m.db.QueryRowContext(ctx, "SELECT data FROM monitor_state WHERE name=?", key).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if err = json.Unmarshal(data, dst); err != nil {
			return fmt.Errorf("monitor %s: %w", key, err)
		}
	}
	if !m.cfg.valid() {
		return errors.New("invalid monitor settings")
	}
	m.days = make(map[string]transfer)
	m.dirty = make(map[string]bool)
	rows, err := m.db.QueryContext(ctx, "SELECT day,rx,tx FROM monitor_traffic ORDER BY day DESC LIMIT 62")
	if err != nil {
		return err
	}
	for rows.Next() {
		var d string
		var t transfer
		if err := rows.Scan(&d, &t.RX, &t.TX); err != nil {
			rows.Close()
			return err
		}
		m.days[d] = t
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = m.db.QueryContext(ctx, "SELECT ts,kills FROM monitor_oom ORDER BY ts DESC LIMIT 20")
	if err != nil {
		return err
	}
	defer rows.Close()
	m.current.OOM = []oom{}
	for rows.Next() {
		var e oom
		if err := rows.Scan(&e.TS, &e.Count); err != nil {
			return err
		}
		m.current.OOM = append(m.current.OOM, e)
	}
	return rows.Err()
}

type minute struct {
	point
	periodic, cpu, memory, io *snapshot
	kills                     []oom
}

func (b *minute) capture(r reading, cfg settings, periodic bool) {
	p := asPoint(r.Current.metrics)
	b.merge(p)
	if periodic {
		b.periodic = &r.Top
	}
	if cfg.CPUThreshold > 0 && p.CPU >= float64(cfg.CPUThreshold) && b.CPUAt == p.TS {
		b.cpu = &r.Top
	}
	if cfg.MemoryThreshold > 0 && p.Memory >= float64(cfg.MemoryThreshold) && b.MemoryAt == p.TS {
		b.memory = &r.Top
	}
	if cfg.IOThreshold > 0 && p.ioPeak >= int64(cfg.IOThreshold)<<20 && b.IOAt == p.TS {
		b.io = &r.Top
	}
	if r.oomKills > 0 {
		b.kills = append(b.kills, oom{p.TS, r.oomKills})
	}
}

// Deduplicate simultaneous peaks without modifying the status already being
// serialized by concurrent readers.
func (b *minute) snapshots() map[int64]snapshot {
	out := make(map[int64]snapshot, 4)
	add := func(src *snapshot, reason string) {
		if src == nil {
			return
		}
		s := *src
		old, exists := out[s.TS]
		if exists && old.Reason != "periodic" {
			reason = old.Reason + "," + reason
		}
		s.Reason = reason
		out[s.TS] = s
	}
	add(b.periodic, "periodic")
	add(b.cpu, "cpu")
	add(b.memory, "memory")
	add(b.io, "io")
	return out
}

func (b *minute) persist(ctx context.Context, tx *sql.Tx) error {
	for _, width := range widths {
		_, err := tx.ExecContext(ctx, writePeak, width, b.TS/width*width,
			b.Load, b.CPU, b.Memory, b.Disk, b.RX, b.TX, b.Read, b.Write, b.CPUAt, b.MemoryAt, b.IOAt, b.ioPeak)
		if err != nil {
			return err
		}
	}
	for ts, s := range b.snapshots() {
		payload, err := json.Marshal(s)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO monitor_top VALUES (?,?)", ts, payload); err != nil {
			return err
		}
	}
	for _, e := range b.kills {
		if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO monitor_oom VALUES (?,?)", e.TS, e.Count); err != nil {
			return err
		}
	}
	return nil
}

func purge(ctx context.Context, tx *sql.Tx, cutoff int64, firstDay string) error {
	// Restrict each deletion to a primary-key range, even with long retention periods.
	for _, width := range widths {
		if _, err := tx.ExecContext(ctx, "DELETE FROM monitor_peaks WHERE width=? AND ts<?", width, cutoff/width*width); err != nil {
			return err
		}
	}
	for _, stmt := range []string{"DELETE FROM monitor_top WHERE ts<?", "DELETE FROM monitor_oom WHERE ts<?"} {
		if _, err := tx.ExecContext(ctx, stmt, cutoff); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM monitor_traffic WHERE day<?", firstDay)
	return err
}

// flush runs with m.mu held. Keep the pending data on failure, including
// the byte counters, so retrying cannot bill traffic twice.
func (m *monitor) flush(ctx context.Context, now time.Time) error {
	if len(m.pending) == 0 {
		return nil
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i := range m.pending {
		if err := m.pending[i].persist(ctx, tx); err != nil {
			return err
		}
	}
	for day := range m.dirty {
		t := m.days[day]
		if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO monitor_traffic VALUES (?,?,?)", day, t.RX, t.TX); err != nil {
			return err
		}
	}
	payload, err := json.Marshal(m.before)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, saveState, "baseline", payload); err != nil {
		return err
	}
	firstDay := now.AddDate(0, 0, -61).Format(time.DateOnly)
	clean := m.lastPurge == 0 || now.Unix()-m.lastPurge >= 3600 || now.Unix() < m.lastPurge
	if clean {
		if err = purge(ctx, tx, m.cfg.cutoff(now.Unix()), firstDay); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if clean {
		m.lastPurge = now.Unix()
		for d := range m.days {
			if d < firstDay {
				delete(m.days, d)
			}
		}
	}
	clear(m.pending)
	m.pending = m.pending[:0]
	clear(m.dirty)
	return nil
}
