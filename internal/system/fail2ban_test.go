package system

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestJailPolicy(t *testing.T) {
	for _, bad := range []jailPolicy{{0, 60, 60}, {3, 0, 60}, {1, 1, 0}, {1, 1, -2}} {
		if bad.validate() == nil {
			t.Fatal("accepted policy", bad)
		}
	}
	p := jailPolicy{4, 600, -1}
	if p.validate() != nil || p.render("ssh") != jailHeader+"[ssh]\nmaxretry = 4\nfindtime = 600\nbantime = -1\n" {
		t.Fatal("invalid drop-in")
	}
	j := jailConfig{path: filepath.Join(t.TempDir(), "sshd.local")}
	next := p.render("sshd")
	calls := 0
	fail := func(first bool) error {
		calls++
		if first {
			return errors.New("failed reload")
		}
		return nil
	}
	if j.apply(next, fail) == nil || calls != 2 {
		t.Fatal("must rollback")
	}
	if _, err := os.Stat(j.path); !os.IsNotExist(err) {
		t.Fatal("new file remains")
	}
	pass := func(bool) error { return nil }
	if err := j.apply(next, pass); err != nil {
		t.Fatal(err)
	}
	if j.apply(next, pass) == nil {
		t.Fatal("overwrote concurrent file")
	}
	j.body = next
	if j.apply("", fail) == nil || j.apply((jailPolicy{7, 90, 600}).render("sshd"), fail) == nil {
		t.Fatal("failed to rollback old file")
	}
	if b, err := os.ReadFile(j.path); err != nil || string(b) != next {
		t.Fatal("old rule lost")
	}
	if err := j.apply("", pass); err != nil {
		t.Fatal(err)
	}
}
