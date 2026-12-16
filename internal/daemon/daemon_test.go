package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func templateText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../deploy/serv-mgr.service")
	if err != nil {
		t.Fatal(err)
	}
	return normalize(string(b))
}
func TestUnitUsesCurrentInstance(t *testing.T) {
	template := templateText(t)
	standard, err := renderUnit(template, "/usr/local/sbin/serv-mgr", "/var/lib/serv-mgr", "", 0)
	if err != nil || standard != template {
		t.Fatal("packaged unit mismatch", err)
	}
	custom, err := renderUnit(template, "/opt/panel dir/serv-mgr", "/opt/state files", "127.0.0.1", 19801)
	if err != nil || !strings.Contains(custom, `ExecStart="/opt/panel dir/serv-mgr" -data-dir "/opt/state files" -bind 127.0.0.1 -port 19801`) || strings.Contains(custom, "StateDirectory=") {
		t.Fatal(custom, err)
	}
	for _, s := range []string{"relative", "/opt/%n", "/srv/$X", "/root/\nExecStart=/other", "/srv/abc\\", "/srv/dir\""} {
		if _, err := renderUnit(template, s, "/root/data", "", 0); err == nil {
			t.Fatal("unexpectedly accepted path", s)
		}
	}
}

type systemdStub struct {
	m               *Manager
	enabled         bool
	failNext, extra string
	calls           []string
}

func stub(t *testing.T) *systemdStub {
	t.Helper()
	m := &Manager{path: filepath.Join(t.TempDir(), unit), expected: templateText(t), privileged: true, handoff: make(chan struct{}), updated: make(chan struct{})}
	fake := &systemdStub{m: m}
	m.systemctl = fake.run
	return fake
}
func (f *systemdStub) run(ctx context.Context, args ...string) (string, error) {
	if args[0] != "daemon-reload" && args[len(args)-1] != unit {
		panic("unexpected unit")
	}
	if args[0] == "show" {
		info := "Id=" + unit + "\nActiveState=inactive\nMainPID=0\n"
		if _, err := os.Stat(f.m.path); errors.Is(err, os.ErrNotExist) {
			return info + "LoadState=not-found\n" + f.extra, nil
		}
		state := "disabled"
		if f.enabled {
			state = "enabled"
		}
		return info + "LoadState=loaded\nFragmentPath=" + f.m.path + "\nRestart=on-failure\nUnitFileState=" + state + "\n" + f.extra, nil
	}
	f.calls = append(f.calls, args[0])
	if f.failNext == args[0] {
		f.failNext = ""
		return "simulated error", errors.New("failed")
	}
	switch args[0] {
	case "enable":
		f.enabled = true
	case "disable":
		f.enabled = false
	case "start", "daemon-reload":
	default:
		panic("unexpected operation")
	}
	return "", nil
}
func (f *systemdStub) post(body string) int {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/daemon", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	mux := http.NewServeMux()
	f.m.Register(mux, "test")
	mux.ServeHTTP(w, r)
	return w.Code
}
func TestRemovalKeepsCurrentProcess(t *testing.T) {
	f := stub(t)
	if err := f.m.install(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.extra = fmt.Sprintf("ActiveState=active\nMainPID=%d\n", os.Getpid())
	s := f.m.inspect(t.Context())
	if !s.Installed || !s.Current || !s.Enabled || s.Issue != "" {
		t.Fatalf("%+v", s)
	}
	if f.post(`{"action":"takeover","confirm":true}`) != 409 {
		t.Fatal("duplicate takeover")
	}
	for _, action := range []string{"disable", "enable", "remove"} {
		if code := f.post(`{"action":"` + action + `","confirm":true}`); code != 200 {
			t.Fatalf("%s %d", action, code)
		}
	}
	if f.enabled || f.m.inspect(t.Context()).Installed {
		t.Fatal("incomplete removal")
	}
	if got := strings.Join(f.calls, ","); got != "daemon-reload,enable,disable,enable,disable,daemon-reload" {
		t.Fatal(got)
	}
}
func TestRollback(t *testing.T) {
	for _, action := range []string{"daemon-reload", "enable"} {
		f := stub(t)
		f.failNext = action
		if err := f.m.install(t.Context()); err == nil {
			t.Fatal("expected install failure")
		}
		if f.enabled || f.m.inspect(t.Context()).Installed {
			t.Fatal("install did not roll back")
		}
	}
	f := stub(t)
	if err := f.m.install(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"disable", "daemon-reload"} {
		f.failNext = action
		if err := f.m.remove(t.Context(), true); err == nil {
			t.Fatal("expected removal failure")
		}
		if !f.enabled || !f.m.matches() {
			t.Fatal("remove did not roll back")
		}
	}
}
func TestProtectForeignUnits(t *testing.T) {
	f := stub(t)
	if err := f.m.install(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	for _, extra := range []string{"DropInPaths=/etc/test.conf", "NeedDaemonReload=yes", "ActiveState=active\nMainPID=12345678", "FragmentPath=/run/systemd/system/other.service", "LoadState=masked"} {
		f.extra = extra
		if f.post(`{"action":"remove","confirm":true}`) != 409 {
			t.Fatal(extra)
		}
	}
	f.extra = ""
	f.m.privileged = false
	if f.post(`{"action":"remove","confirm":true}`) != 409 {
		t.Fatal("non-root mutation")
	}
	f.m.privileged = true
	if f.post(`{"action":"remove"}`) != 400 || f.post(`{"action":"remove","unit":"other.service","confirm":true}`) != 400 {
		t.Fatal("accepted invalid action")
	}
	foreign := []byte(f.m.expected + "# user change\n")
	if err := os.WriteFile(f.m.path, foreign, 0644); err != nil {
		t.Fatal(err)
	}
	if f.post(`{"action":"remove","confirm":true}`) != 409 {
		t.Fatal("foreign unit modification")
	}
	if err := f.m.create(); err == nil {
		t.Fatal("overwrote an existing unit")
	}
	got, err := os.ReadFile(f.m.path)
	if err != nil || string(got) != string(foreign) || len(f.calls) != 0 {
		t.Fatal("foreign unit modified")
	}
}

func TestUpgradePreviousRestartDelay(t *testing.T) {
	f := stub(t)
	if !strings.Contains(f.m.expected, "\nRestartSec=2\n") {
		t.Fatal("new units must restart after two seconds")
	}
	previous := f.m.legacyUnit()
	if err := os.WriteFile(f.m.path, []byte(previous), 0644); err != nil {
		t.Fatal(err)
	}
	f.enabled = true
	f.extra = fmt.Sprintf("ActiveState=active\nMainPID=%d\n", os.Getpid())
	if s := f.m.inspect(t.Context()); s.Issue != "" || !s.Legacy || s.Preview != previous {
		t.Fatalf("legacy service not recognized: %+v", s)
	}
	f.failNext = "daemon-reload"
	const request = `{"action":"upgrade","confirm":true}`
	if f.post(request) != 500 || !f.m.matchesText(previous) {
		t.Fatal("reload failure did not restore previous unit")
	}
	if f.post(request) != 200 || !f.m.matchesText(f.m.expected) {
		t.Fatal("upgrade failed")
	}
	if s := f.m.inspect(t.Context()); s.Legacy || !s.Enabled || !s.Current || s.Issue != "" {
		t.Fatalf("upgrade changed process: %+v", s)
	}
	if f.post(request) != 409 {
		t.Fatal("accepted stale upgrade request")
	}
	for _, action := range f.calls {
		if action != "daemon-reload" {
			t.Fatalf("unexpected systemd action: %s", action)
		}
	}
}
