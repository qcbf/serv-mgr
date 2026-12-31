package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestBuildVersion(t *testing.T) {
	for _, tc := range []struct{ previous, override, want string }{
		{"1.0.0\n", "", "1.0.1"},
		{"1.2.9", "", "1.2.10"},
		{"1.2.99", "", "1.2.100"},
		{"1.2.3", "v2.0.0", "2.0.0"},
		{"1.2.3", "1.0", ""},
		{"1.2.3", "dev-20261216", ""},
		{"1.2.3", "1.2.03", ""},
		{"1.2.18446744073709551615", "", ""},
	} {
		got, err := buildVersion(tc.previous, tc.override)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%+v: got %q, %v", tc, got, err)
		}
	}
}

func TestVersionAdvancesOnlyAfterSuccessfulPackaging(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil || testing.Short() {
		t.Skip("requires a Go compiler")
	}
	t.Chdir(t.TempDir())
	t.Setenv("SERV_MGR_VERSION", "")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	for _, dir := range []string{"dist", "deploy"} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{
		"go.mod": "module serv-mgr\ngo 1.25\n", "main.go": "package main\nvar version string\nfunc main(){println(version)}\n",
		"VERSION": "1.0.0\n", "LICENSE": "", "deploy/serv-mgr.service": "", "deploy/nginx-panel.conf.example": "",
	} {
		if err := os.WriteFile(name, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []string{"1.0.0", "1.0.1", "1.0.2"} {
		// The first attempt fails at the last ZIP entry.
		if i == 1 {
			if err := os.WriteFile("README.md", nil, 0644); err != nil {
				t.Fatal(err)
			}
		}
		if err := build(); (err != nil) != (i == 0) {
			t.Fatalf("build %d: %v", i, err)
		}
		v, err := os.ReadFile("VERSION")
		if err != nil || strings.TrimSpace(string(v)) != want {
			t.Fatalf("build %d: want %s, got %q: %v", i, want, v, err)
		}
	}
	for _, name := range []string{"serv-mgr", "serv-mgr-linux-amd64.zip"} {
		data, err := os.ReadFile("dist/" + name)
		if err != nil {
			t.Fatal(err)
		}
		line, err := os.ReadFile("dist/" + name + ".sha256")
		if err != nil || string(line) != fmt.Sprintf("%x  %s\n", sha256.Sum256(data), name) {
			t.Errorf("checksum for %s: %q, %v", name, line, err)
		}
	}
}
