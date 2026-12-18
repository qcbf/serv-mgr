package system

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func cleanupFixture(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("archive"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-14 * 24 * time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	return p
}

func waitCleanup(t *testing.T, m *cleanupManager, phase string) cleanupJob {
	t.Helper()
	until := time.Now().Add(20 * time.Second)
	for time.Now().Before(until) {
		d, _ := m.read(nil)
		j := d["job"].(cleanupJob)
		if j.Phase != "scanning" && j.Phase != "cleaning" {
			if j.Phase != phase {
				t.Fatalf("want %q, got %+v", phase, j)
			}
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("cleanup did not finish")
	return cleanupJob{}
}

func TestLinuxCleanupPreviewAndDelete(t *testing.T) {
	ctx := t.Context()
	m, _ := newCleanupManager(ctx, nil, &sync.Mutex{})
	m.prefix = t.TempDir()
	defer m.discard()
	add := func(name string) string { return cleanupFixture(t, m.prefix, name) }
	web := "/var/log/nginx/"
	old := add(web + "access.log.2.gz")
	replaced := add(web + "error.log.1")
	openedLater := add(web + "second.log.1")
	changed := add(web + "changed.log.1")
	active := add(web + "access.log")
	hard := add(web + "hard.log.1")
	if err := os.Link(hard, m.prefix+"/other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(old, m.prefix+web+"link.log.1"); err != nil {
		t.Fatal(err)
	}
	outside := add("/outside/access.log.2")
	if err := os.Symlink(filepath.Dir(outside), m.prefix+web+"link"); err != nil {
		t.Fatal(err)
	}
	recent := add(web + "recent.log.1")
	if err := os.Chtimes(recent, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	held := add(web + "held.log.2")
	f, err := os.Open(held)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tmp := add("/tmp/file.tmp")
	cache := add("/root/.cache/pip/wheels/00/archive.whl")
	untouched := add("/var/log/syslog.2.xz")
	backup := add("/opt/backup/logs/x.log.3")
	readTmp := add("/tmp/recent.tmp")
	if err := os.Chtimes(readTmp, time.Now(), time.Now().Add(-14*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	post := func(req cleanupRequest, status int) {
		t.Helper()
		if os.Geteuid() != 0 {
			t.Skip("requires Linux root for authenticated actions")
		}
		b, _ := json.Marshal(req)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/system/cleanup", strings.NewReader(string(b)))
		r.Header.Set("Content-Type", "application/json")
		m.handle(w, r)
		if w.Code != status {
			t.Fatalf("got %d want %d, %s", w.Code, status, w.Body.String())
		}
	}
	post(cleanupRequest{Action: "scan", Confirm: true, Days: 7}, 200)
	j := waitCleanup(t, m, "ready")
	if j.Count != 7 || j.Groups["web"].Count != 4 || j.Groups["web"].Total <= j.Groups["web"].Bytes {
		t.Fatalf("unexpected preview: %+v web=%+v", j, j.Groups["web"])
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	m.download(w, httptest.NewRequest("GET", "/api/system/cleanup?manifest="+j.ID, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/var/log/nginx/access.log.2.gz") || strings.Count(w.Body.String(), "\n") != j.Count+1 {
		t.Fatal("incomplete manifest", w.Code, w.Body.String())
	}
	clean := cleanupRequest{Action: "clean", Confirm: true, Categories: []string{"web", "temp"}, ID: "wrong"}
	post(clean, 409)
	clean.ID = j.ID
	bad := clean
	bad.Categories = []string{"unknown"}
	post(bad, 400)
	m.writes.Lock()
	post(clean, 409)
	m.writes.Unlock()
	if err := os.Rename(replaced, replaced+".moved"); err != nil {
		t.Fatal(err)
	}
	add(web + "error.log.1")
	if err := os.WriteFile(changed, []byte("modified and growing"), 0600); err != nil {
		t.Fatal(err)
	}
	second, err := os.Open(openedLater)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	newFile := add(web + "after.log.1")
	post(clean, 200)
	j = waitCleanup(t, m, "done")
	if j.Removed != 2 || j.Skipped != 3 {
		t.Fatalf("unexpected result: %+v", j)
	}
	post(clean, 409)
	for _, p := range []string{old, tmp} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s not removed: %v", p, err)
		}
	}
	for _, p := range []string{active, held, hard, replaced, changed, openedLater, recent, cache, untouched, backup, readTmp, newFile, outside} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("unexpected deletion %s: %v", p, err)
		}
	}
}

func TestLargeCleanupAndCancellation(t *testing.T) {
	m, _ := newCleanupManager(t.Context(), nil, &sync.Mutex{})
	m.prefix = t.TempDir()
	const files = 2049
	for n := 1; n <= files; n++ {
		cleanupFixture(t, m.prefix, fmt.Sprintf("/var/log/service/app.log.%d.gz", n))
	}
	// Holding mu here makes cancellation deterministic before publishing the first directory.
	m.mu.Lock()
	m.start(7, nil)
	m.cancel()
	m.mu.Unlock()
	waitCleanup(t, m, "cancelled")
	m.mu.Lock()
	m.start(7, nil)
	m.mu.Unlock()
	j := waitCleanup(t, m, "ready")
	if j.Count != files || len(j.Groups["system"].Samples) != 6 {
		t.Fatalf("bad preview %+v", j)
	}
	for _, id := range []string{j.ID, "stale"} {
		w := httptest.NewRecorder()
		m.download(w, httptest.NewRequest("GET", "/api/system/cleanup?manifest="+id, nil))
		if id == j.ID && strings.Count(w.Body.String(), "\n") != files+1 || id != j.ID && w.Code != 409 {
			t.Fatalf("incorrect manifest response %d size %d", w.Code, w.Body.Len())
		}
	}
	m.due(time.Now().Add(13 * time.Hour))
	if m.preview != nil || m.job.Phase != "expired" {
		t.Fatal("preview did not expire")
	}
	m.mu.Lock()
	m.start(7, []string{"system"})
	m.mu.Unlock()
	j = waitCleanup(t, m, "done")
	// The host process scan can report permission warnings outside the fixture tree.
	if j.Removed != files || j.Skipped != 0 {
		t.Fatalf("bad cleanup %+v", j)
	}
	entries, err := os.ReadDir(filepath.Join(m.prefix, "var/log/service"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected an empty fixture directory, got %d entries, read error: %v", len(entries), err)
	}
}

func TestLinuxCleanupSchedulePersists(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	// Do not start the live ticker. Drive the same due() method with a test clock.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m, err := newCleanupManager(ctx, db, &sync.Mutex{})
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.prefix = t.TempDir()
	target := cleanupFixture(t, m.prefix, "/var/log/syslog.5")
	keep := cleanupFixture(t, m.prefix, "/var/log/nginx/error.log.1")
	now := time.Now().AddDate(2, 0, 0)
	s := cleanupSchedule{Enabled: true, Days: 7, Time: "04:15", Weekday: -1, Categories: []string{"system"}}
	if err := m.save(s, now); err != nil {
		t.Fatal(err)
	}
	m.mu.Unlock()
	m.due(now)
	d, _ := m.read(nil)
	if d["job"].(cleanupJob).Phase != "" {
		t.Fatal("ran before due")
	}
	now = now.AddDate(0, 0, 4)
	m.due(now)
	j := waitCleanup(t, m, "done")
	if !j.Automatic || j.Removed != 1 {
		t.Fatalf("unexpected result: %+v", j)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("scheduled file still exists")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("unselected file removed")
	}
	cancel()
	m2, err := newCleanupManager(t.Context(), db, &sync.Mutex{})
	if err != nil {
		t.Fatal(err)
	}
	m2.mu.Lock()
	m2.prefix = m.prefix
	m2.mu.Unlock()
	m2.due(now)
	d, _ = m2.read(nil)
	if d["job"].(cleanupJob).Phase != "" || !d["schedule"].(cleanupSchedule).Enabled || d["next"] != s.nextAfter(now) || len(d["history"].([]cleanupJob)) != 1 {
		t.Fatalf("duplicated run or lost settings: %+v", d)
	}
}
