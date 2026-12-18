package system

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestPassiveSystem(t *testing.T) {
	m := http.NewServeMux()
	if err := Register(context.Background(), m, nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/system/bad", 404},
		{"GET", "/api/system/host", 200},
		{"GET", "/api/system/network", 200},
		{"GET", "/api/system/files?path=/", 200},
	} {
		w := httptest.NewRecorder()
		m.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status {
			t.Errorf("%s %s = %d %q", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	if runtime.GOOS != "linux" {
		w := httptest.NewRecorder()
		m.ServeHTTP(w, httptest.NewRequest("POST", "/api/system/host", strings.NewReader("{}")))
		if w.Code != 501 {
			t.Fatalf("unexpected system mutation response: %d", w.Code)
		}
	}
}

func TestSystemPaths(t *testing.T) {
	for _, p := range []string{"", "a", "//home", "/home/../etc", "/etc/", "/dev", "/proc/self", "/run/sshd", "/sys/class", "/a\nb", "/nul\x00"} {
		if validPath(p) {
			t.Errorf("accepted %q", p)
		}
	}
	for _, p := range []string{"/", "/root", "/etc/hosts", "/srv/网站", "/sysctl", "/test/.env"} {
		if !validPath(p) {
			t.Errorf("rejected %q", p)
		}
	}
	for _, p := range []string{"/", "/etc/passwd", "/etc/ssh/sshd_config.d/a", "/etc/fstab", swapPath, "/root/.ssh/authorized_keys"} {
		if !protected(p) {
			t.Errorf("not protected: %q", p)
		}
	}
}

func TestAtomicEditor(t *testing.T) {
	d, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	save := func(content, version string) error {
		return commitFile(d, "file", strings.NewReader(content), fileWriteOptions{mode: 0600, version: version})
	}
	if err := save("v1", ""); err != nil {
		t.Fatal(err)
	}
	if err := save("v2", ""); err == nil {
		t.Fatal("overwrote on create")
	}
	if err := save("v2", digest("bad")); err == nil {
		t.Fatal("stale edit accepted")
	}
	if err := save("v2", digest("v1")); err != nil {
		t.Fatal(err)
	}
	if err := commitFile(d, "file", io.MultiReader(strings.NewReader("partial"), brokenReader{}), fileWriteOptions{version: digest("v2")}); err == nil {
		t.Fatal("accepted partial write")
	}
	b, err := d.ReadFile("file")
	if err != nil || string(b) != "v2" {
		t.Fatalf("wrong content: %q err=%v", b, err)
	}
	entries, err := os.ReadDir(d.Name())
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary files left: %v %v", entries, err)
	}
	if err := d.Symlink("file", "symlink"); err == nil {
		if err := commitFile(d, "symlink", strings.NewReader("new"), fileWriteOptions{version: digest("v2")}); err == nil {
			t.Fatal("followed symlink on save")
		}
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errors.New("broken reader") }

func TestNetwork(t *testing.T) {
	before := "# record\nsearch example.com\nnameserver 192.0.2.1\noptions ndots:2\n"
	ips, err := validServers("1.1.1.1\n2001:db8::1")
	if err != nil {
		t.Fatal(err)
	}
	result := replaceServers(before, ips)
	if names := nameservers(result); !reflect.DeepEqual(names, ips) || !strings.Contains(result, "options ndots:2") || !strings.Contains(result, "search example.com") {
		t.Fatalf("bad DNS replace %q", result)
	}
	for _, bad := range []string{"", "127.0.0.1;passwd", "-q", "::", "fe80::1%eth0", "8.8.8.8\noptions foo"} {
		if _, err := validServers(bad); err == nil {
			t.Error("bad IP accepted", bad)
		}
	}
	const good = "# preserved\n127.0.0.1 localhost my.host\n::1 ip6-localhost ip6-loopback # ipv6\n"
	if err := validHosts(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "1.2.3.4 localhost", good + "1.2.3.4 bad;cmd", good + "1.2.3.4", good + "host name"} {
		if err := validHosts(bad); err == nil {
			t.Error("bad hosts accepted", bad)
		}
	}
	for _, bad := range []string{"foo;bar", "foo..bar", "-foo", "foo-", "example.com/", "."} {
		if validDomain(bad) {
			t.Error("bad domain accepted", bad)
		}
	}
}

func TestUsers(t *testing.T) {
	got := loginUsers("root:x:0:0::/root:/bin/bash\nsys:x:2:2::/tmp:/bin/sh\nbin:x:1000:1000::/foo:/usr/sbin/nologin\nalice:x:1001:1001::/home/alice:/bin/bash\n;echo:x:1002:1002::/home/alice:/bin/bash")
	if !reflect.DeepEqual(got, []string{"root", "alice"}) {
		t.Fatalf("invalid local login users %v", got)
	}
}

func TestDaemonParsers(t *testing.T) {
	cfg := effectiveSSH("port 22\nlistenaddress [::]:22\nlistenaddress 0.0.0.0:22\nx11forwarding no\nclientaliveinterval 30\n")
	if cfg["listenaddress"] != "[::]:22, 0.0.0.0:22" || cfg["clientaliveinterval"] != "30" || len(cfg) != 3 {
		t.Errorf("bad ssh fields %v", cfg)
	}
	zero := 0
	if _, err := sshDirectives(change{Count: &zero}); err != nil {
		t.Error("OpenSSH supports zero keepalive retries", err)
	}
	names := jailNames("Status\n|- Number of jail:\t2\n`- Jail list:\tsshd, nginx-http-auth, ../invalid, -bad")
	if !reflect.DeepEqual(names, []string{"sshd", "nginx-http-auth"}) {
		t.Errorf("bad jail names %v", names)
	}
	st := jailStatus("|  |- Currently failed:\t4\n   |- Currently banned: 2\n   |- Banned IP list: 192.0.2.1 bad 2001:db8::42\n")
	if st["failed"] != "4" || st["banned"] != "2" || !reflect.DeepEqual(st["ips"], []string{"192.0.2.1", "2001:db8::42"}) {
		t.Errorf("bad jail status %v", st)
	}
}

func TestSwapEntries(t *testing.T) {
	const base = "# fstab\nUUID=abc / ext4 defaults 0 1\n/swap none swap sw 0 0\n"
	added, err := updateFstab(base, true)
	if err != nil || added != base+fstabLine+"\n" {
		t.Fatalf("failed to add entry %q %v", added, err)
	}
	again, err := updateFstab(added, true)
	if err != nil || again != added {
		t.Fatalf("not idempotent %q %v", again, err)
	}
	restored, err := updateFstab(again, false)
	if err != nil || restored != base {
		t.Fatalf("base not restored %q %v", restored, err)
	}
	if _, err := updateFstab(base+swapPath+" none swap sw 0 0\n", true); err == nil {
		t.Errorf("overwrote foreign entry")
	}
	devices := parseSwap("Filename Type Size Used Priority\n/swap file 1024 512 -2\nbad record\n")
	if len(devices) != 1 || devices[0].Total != mib || devices[0].Used != mib/2 || devices[0].Priority != -2 {
		t.Errorf("bad swap parser %v", devices)
	}
}
