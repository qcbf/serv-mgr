package monitor

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func testDB(t testing.TB) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

func testMonitor(t testing.TB, db *sql.DB) *monitor {
	t.Helper()
	m := &monitor{db: db}
	if err := m.restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPeakAttributionAndRecovery(t *testing.T) {
	db := testDB(t)
	m := testMonitor(t, db)
	ctx := t.Context()
	start := int64(1800000000 / 10800 * 10800)
	for i := int64(0); i < 120; i += 5 {
		ts := start + i
		r := reading{netDelta: transfer{100, 200}}
		r.Current.metrics = metrics{TS: ts, CPU: 10, Memory: 11}
		r.Supported = true
		r.Top = live(ts)
		switch i {
		case 5:
			r.Current.CPU = 86
		case 15:
			r.Current.CPU = 98
		case 20:
			r.Current.Memory = 97
		case 25:
			r.Current.Read = 25 << 20
		case 30:
			r.oomKills = 2
		case 80:
			r.Current.CPU = 99
			r.Current.Memory = 95
			r.Current.Write = 28 << 20
		}
		r.Top.CPU = append(r.Top.CPU, process{PID: int(i) + 1, Name: "worker", CPU: r.Current.CPU})
		m.record(ctx, time.Unix(ts, 0).UTC(), r, baseline{Boot: "host"})
	}
	s, err := m.nearest(ctx, start+80)
	if err != nil || s == nil || s.Reason != "cpu,memory,io" || s.CPU[0].PID != 81 {
		t.Fatalf("pending snapshot %+v %v", s, err)
	}
	h, err := m.history(ctx, start, start+119, 360)
	if err != nil || len(h.Points) != 24 || h.Step != 5 {
		t.Fatalf("live history %+v %v", h, err)
	}
	if err := m.flush(ctx, time.Unix(start+119, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	if len(m.pending) != 0 || len(m.dirty) != 0 {
		t.Fatal("pending data not cleared")
	}
	m = testMonitor(t, db)
	if len(m.current.OOM) != 1 || m.current.OOM[0].Count != 2 || m.before.Boot != "host" {
		t.Fatal("lost OOM or baseline")
	}
	stats := report(time.Unix(start+119, 0).UTC(), m.cfg, m.days)
	if stats.Today != (transfer{2400, 4800}) {
		t.Fatalf("lost traffic %+v", stats)
	}
	s, err = m.nearest(ctx, start+16)
	if err != nil || s == nil || s.TS != start+15 || s.CPU[0].PID != 16 || s.Reason != "cpu" {
		t.Fatalf("recovered snapshot %+v %v", s, err)
	}
	if s, err = m.nearest(ctx, start+86400); err != nil || s != nil {
		t.Fatalf("misattributed snapshot %+v %v", s, err)
	}
	for _, period := range []int64{7 * 86400, 90 * 86400} {
		h, err = m.history(ctx, start, start+period, 360)
		if err != nil || len(h.Points) != 1 {
			t.Fatalf("rollup %+v %v", h, err)
		}
		p := h.Points[0]
		if p.CPU != 99 || p.CPUAt != start+80 || p.Memory != 97 || p.MemoryAt != start+20 ||
			p.IOAt != start+80 || p.Read != 25<<20 || p.Write != 28<<20 {
			t.Fatalf("merged peak %+v", p)
		}
	}
	h, err = m.history(ctx, start, start+119, 360)
	if err != nil || len(h.Points) != 2 || h.Points[0].CPUAt != start+15 || h.Points[1].CPUAt != start+80 {
		t.Fatalf("historical minute peaks %+v %v", h, err)
	}
}

func TestFlushRetryAndPruning(t *testing.T) {
	db := testDB(t)
	m := testMonitor(t, db)
	now := time.Now()
	ctx := t.Context()
	r := reading{netDelta: transfer{1, 2}, oomKills: 1}
	r.Current.metrics = metrics{TS: now.Unix(), CPU: 99}
	r.Top = live(now.Unix())
	m.record(ctx, now, r, baseline{})
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := m.flush(canceled, now); err == nil || len(m.pending) == 0 {
		t.Fatal("lost pending data")
	}
	if err := m.flush(ctx, now); err != nil {
		t.Fatal(err)
	}
	later := now.AddDate(0, 0, 15)
	r.Current.TS = later.Unix()
	r.Top = live(later.Unix())
	m.record(ctx, later, r, baseline{})
	if err := m.flush(ctx, later); err != nil {
		t.Fatal(err)
	}
	for table, n := range map[string]int{"monitor_top": 1, "monitor_peaks": 3, "monitor_oom": 1, "monitor_traffic": 2} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != n {
			t.Fatalf("bad retention %s=%d %v", table, count, err)
		}
	}
}

func TestMonitorAPI(t *testing.T) {
	db := testDB(t)
	mux := http.NewServeMux()
	stop, err := Start(t.Context(), mux, db)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "/api/monitor/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		mux.ServeHTTP(out, req)
		if out.Code != want || !json.Valid(out.Body.Bytes()) {
			t.Fatalf("%s %d: %s", path, out.Code, out.Body)
		}
		return out.Body.Bytes()
	}
	var s status
	if err := json.Unmarshal(call("GET", "now", "", 200), &s); err != nil || s.Top.Memory == nil || s.OOM == nil || s.Interfaces == nil {
		t.Fatalf("bad live status %+v %v", s, err)
	}
	call("GET", "history", "", 200)
	call("GET", "history?limit=1", "", 400)
	call("GET", "history?format=zip&limit=1", "", 400)
	call("GET", "history?from=10&to=1", "", 400)
	call("GET", "history?from=bad", "", 400)
	call("GET", "top", "", 400)
	call("GET", "top?at=1", "", 200)
	call("GET", "settings", "", 200)
	call("POST", "settings", `{"interface":"not/a/nic"}`, 400)
	call("POST", "settings", `{"snapshotMinutes":-1}`, 400)
	call("POST", "settings", `{"retentionDays":365,"snapshotMinutes":360}`, 200)
	call("GET", "history?from=1700000000&to=1800000000", "", 200)
	call("POST", "settings", `{"retentionDays":0,"snapshotMinutes":0}`, 200)
	call("POST", "settings", `{"retentionDays":15,"quotaGiB":2.5}`, 200)
	wait, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for i := 0; i < 2; i++ {
		if err := stop(wait); err != nil {
			t.Fatal(err)
		}
	}
	m := testMonitor(t, db)
	if m.cfg.RetentionDays != 15 || m.cfg.QuotaGiB != 2.5 || m.cfg.CPUThreshold != defaults.CPUThreshold {
		t.Fatal(m.cfg)
	}
}

func TestHistoryZIP(t *testing.T) {
	m := testMonitor(t, testDB(t))
	for ts := int64(1200); ts < 1800; ts += 5 {
		m.recent.push(metrics{TS: ts, CPU: 42, Memory: 64})
	}
	get := func(format string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/monitor/history?from=1200&to=1800"+format, nil)
		m.getHistory(w, req)
		return w
	}
	plain, packed := get(""), get("&format=zip")
	if !json.Valid(plain.Body.Bytes()) || packed.Code != 200 || packed.Header().Get("Content-Type") != "application/zip" ||
		packed.Header().Get("Content-Encoding") != "" || packed.Body.Len() >= plain.Body.Len() {
		t.Fatalf("unexpected history response: %d %v (%d vs %d bytes)", packed.Code, packed.Header(), packed.Body.Len(), plain.Body.Len())
	}
	z, err := zip.NewReader(bytes.NewReader(packed.Body.Bytes()), int64(packed.Body.Len()))
	if err != nil || len(z.File) != 1 || z.File[0].Name != "history.json" {
		t.Fatalf("invalid history archive: %v", err)
	}
	f, err := z.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	body, err := io.ReadAll(f)
	if err != nil || !bytes.Equal(body, plain.Body.Bytes()) {
		t.Fatal("history ZIP did not match the default JSON response", err)
	}
}

func BenchmarkHistorySevenDays(b *testing.B) {
	db := testDB(b)
	m := testMonitor(b, db)
	start := int64(1800000000 / 10800 * 10800)
	end := start + 7*86400
	for _, width := range widths {
		_, err := db.Exec(`WITH RECURSIVE ticks(ts) AS (
		  SELECT ? UNION ALL SELECT ts+? FROM ticks WHERE ts < ?
		) INSERT INTO monitor_peaks
		SELECT ?,ts,1.43,35.2,60.15,78,4096,8192,65536,2048,ts,ts,ts,67584 FROM ticks`, start, width, end, width)
		if err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		h, err := m.history(b.Context(), start, end, 360)
		if err != nil || len(h.Points) != 337 {
			b.Fatalf("history %d, %v", len(h.Points), err)
		}
	}
}

func TestNoPurgeOrSnapshots(t *testing.T) {
	m := testMonitor(t, testDB(t))
	m.cfg.RetentionDays, m.cfg.SnapshotMinutes = 0, 0
	m.cfg.CPUThreshold, m.cfg.MemoryThreshold, m.cfg.IOThreshold = 0, 0, 0
	now := time.Now()
	r := reading{oomKills: 1}
	r.Current.metrics = metrics{TS: now.Unix(), CPU: 100, Memory: 100, Read: 1 << 31}
	r.Top = live(now.Unix())
	m.record(t.Context(), now, r, baseline{})
	if len(m.pending[0].snapshots()) != 0 {
		t.Fatal("disabled snapshots still recorded")
	}
	if err := m.flush(t.Context(), now.AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := m.db.QueryRow("SELECT count(*) FROM monitor_peaks").Scan(&count); err != nil || count == 0 || len(m.recentOOM(now.AddDate(1, 0, 0).Unix())) != 1 {
		t.Fatal("unlimited retention dropped data", err)
	}
}
