package system

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCleanupRules(t *testing.T) {
	id := strings.Repeat("a", 64)
	docker := "/var/lib/docker/containers/" + id + "/" + id + "-json.log"
	for p, want := range map[string]string{
		"/var/log/syslog.12.gz": "system", "/var/log/messages-20260301": "system",
		"/var/log/apt/history.log.4.xz": "system", "/var/log/dpkg.log.2.gz": "system",
		"/var/log/atop/atop_20260504": "system", "/var/log/sysstat/sa04": "system",
		"/opt/server/logs/localhost_access_log.2026-11-10.txt":                    "apps",
		"/root/.pm2/logs/node-out__2026-10-21_23-01-23.log":                       "apps",
		"/var/cache/nginx/8/1a/abcd1234abcd1234abcd1234abcd1234":                  "cache",
		"/home/alex/.cache/thumbnails/large/abcd1234abcd1234abcd1234abcd1234.png": "cache",
		"/var/cache/fontconfig/abcd1234abcd1234abcd1234abcd1234-le64.cache-8":     "cache",
		"/var/log/nginx/serv-mgr-a.test.access.log.1":                             "web", "/www/wwwlogs/example.log-2026-03-01.gz": "web",
		"/var/log/httpd/error_log-20260915": "web", "/var/log/pods/ns/worker/0.log.20260121-090804.gz": "containers",
		"/var/log/journal/abc/system@0123456789abcdef0123456789abcdef-0123456789abcdef-0123456789abcdef.journal": "journal",
		docker + ".3.gz": "containers", "/opt/worker/logs/worker.log.1": "apps", "/srv/log/catalina.2026-01-01.log": "apps",
		"/root/.npm/_logs/2026-01-01-debug-0.log": "apps", "/home/me/.cache/pip/http-v2/a/pkg.body": "build",
		"/home/user/.npm/_cacache/content-v2/sha512/01/05/x": "build", "/root/.cache/go-build/ea/eaabc-a": "build",
		"/var/cache/apt/archives/my.deb": "packages", "/var/cache/dnf/repo/packages/a.rpm": "packages",
		"/var/cache/pacman/pkg/a.pkg.tar.zst": "packages", "/var/cache/apk/name.apk": "packages",
		"/tmp/b123.tmp": "temp", "/var/tmp/tmp.e55e45ed65": "temp", "/tmp/go-build3444444/b1/main.a": "temp",
		"/var/crash/app.crash": "crash", "/var/lib/systemd/coredump/core.api.12.zst": "crash",
	} {
		if kind, ok := cleanupKind(p); !ok || kind != want {
			t.Errorf("%s: got %s %v, want %s", p, kind, ok, want)
		}
	}
	for _, p := range []string{
		"/var/log/syslog", "/var/log/nginx/access.log", "/var/log/auth.log.1", "/var/log/secure-20260214",
		"/var/log/audit/audit.log.2.gz", "/var/log/btmp.1", "/var/log/wtmp.2.gz", "/var/log/lastlog",
		"/var/log/journal/x/system.journal", "/run/log/journal/x/user-1000.journal", docker,
		"/var/log/mysql/mysql-bin.000038", "/opt/api/config.log.1", "/srv/data/logs/db.sqlite", "/home/user/notes.txt",
		"/var/cache/apt/archives/lock", "/var/cache/apt/archives/partial/x.deb", "/var/cache/apt/pkgcache.bin",
		"/var/tmp/document.txt", "/tmp/important.sql", "/tmp/x.lock", "/tmp/p.db", "/var/crash/README",
		"/var/cache/nginx/something.conf", "/app/logs/news-2024-01-01.txt",
		"/home/user/.cache/huggingface/models/model", "/home/user/.ssh/key", "/root/.npmrc",
	} {
		if kind, ok := cleanupKind(p); ok {
			t.Errorf("should not clean %s as %s", p, kind)
		}
	}
}

func TestCleanupSchedule(t *testing.T) {
	s := cleanupSchedule{Enabled: true, Time: "03:00", Weekday: -1, Days: 7, Categories: []string{"web", "temp"}}
	now := time.Date(2026, 12, 31, 2, 59, 59, 0, time.FixedZone("CST", 8*3600))
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	if got := s.nextAfter(now); got != "2026-12-31 03:00" {
		t.Fatal(got)
	}
	if got := s.nextAfter(now.Add(time.Second)); got != "2027-01-01 03:00" {
		t.Fatal(got)
	}
	s.Weekday = int(time.Thursday)
	if got := s.nextAfter(now.Add(time.Minute)); got != "2027-01-07 03:00" {
		t.Fatal(got)
	}
	s.Enabled = false
	if s.nextAfter(now) != "" {
		t.Fatal("disabled schedule was queued")
	}
	s.Enabled = true
	for _, bad := range []func(*cleanupSchedule){
		func(c *cleanupSchedule) { c.Time = "24:00" }, func(c *cleanupSchedule) { c.Time = "3:00" },
		func(c *cleanupSchedule) { c.Weekday = 7 }, func(c *cleanupSchedule) { c.Weekday = -2 },
		func(c *cleanupSchedule) { c.Days = 0 }, func(c *cleanupSchedule) { c.Days = 3651 },
		func(c *cleanupSchedule) { c.Categories = nil }, func(c *cleanupSchedule) { c.Categories = []string{"web", "web"} },
		func(c *cleanupSchedule) { c.Categories = []string{"/etc"} },
	} {
		c := s
		bad(&c)
		if c.validate() == nil {
			t.Errorf("accepted invalid schedule %+v", c)
		}
	}
}

func TestCleanupHTTPGuards(t *testing.T) {
	mux := http.NewServeMux()
	if err := Register(context.Background(), mux, nil); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/system/cleanup", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), runtime.GOOS) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, body := range []string{`{"action":"clean"}`, `{"action":"scan","confirm":true,"days":0}`,
		`{"action":"clean","confirm":true,"path":"/tmp"}`, `{"action":"clean","confirm":true,"id":"stale"}`} {
		r := httptest.NewRequest("POST", "/api/system/cleanup", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code < 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
