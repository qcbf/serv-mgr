package daemon

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"testing/iotest"
)

func updateZip(t *testing.T, program []byte, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range names {
		h := &zip.FileHeader{Name: name, Method: zip.Store}
		if name == "link" {
			h.SetMode(os.ModeSymlink | 0777)
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(program); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func oldProgram(t *testing.T) (string, os.FileInfo) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "custom-panel")
	if err := os.WriteFile(path, []byte("old"), 0750); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, st
}

func TestRejectedUpdatesLeaveProgramIntact(t *testing.T) {
	exe, running := oldProgram(t)
	payload := []byte("invalid binary")
	badCRC := updateZip(t, payload, "serv-mgr")
	badCRC[bytes.Index(badCRC, payload)] ^= 1
	for name, body := range map[string][]byte{
		"corrupt":   []byte("not a zip"),
		"missing":   updateZip(t, payload, "README.md"),
		"empty":     updateZip(t, nil, "serv-mgr"),
		"duplicate": updateZip(t, payload, "serv-mgr", "serv-mgr"),
		"unsafe":    updateZip(t, payload, "serv-mgr", "../outside"),
		"link":      updateZip(t, payload, "serv-mgr", "link"),
		"binary":    updateZip(t, payload, "serv-mgr"),
		"checksum":  badCRC,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := programEntry(bytes.NewReader(body), int64(len(body)))
			if name != "binary" && name != "checksum" && !errors.Is(err, errPackage) {
				t.Fatalf("accepted invalid archive structure: %v", err)
			}
			if err := installUpdate(t.Context(), exe, running, bytes.NewReader(body)); !errors.Is(err, errPackage) {
				t.Fatalf("expected package error, got %v", err)
			}
		})
	}
	partial := io.MultiReader(bytes.NewReader(payload), iotest.ErrReader(io.ErrUnexpectedEOF))
	if err := installUpdate(t.Context(), exe, running, partial); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	assertProgram(t, exe, []byte("old"))
}

func assertProgram(t *testing.T, exe string, expected []byte) {
	t.Helper()
	data, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(data, expected) {
		t.Fatal("unexpected program contents", err)
	}
	files, err := os.ReadDir(filepath.Dir(exe))
	if err != nil || len(files) != 1 {
		t.Fatal("unexpected files after update", files, err)
	}
}

func TestInstallUpdate(t *testing.T) {
	// Build a minimal Linux fixture with real Go module metadata. Never run it.
	if _, err := exec.LookPath("go"); err != nil || testing.Short() {
		t.Skip("requires a Go compiler")
	}
	dir := t.TempDir()
	for name, body := range map[string]string{"go.mod": "module serv-mgr\ngo 1.25\n", "main.go": "package main\nfunc main() {}\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-ldflags=-s -w", "-o", "fixture", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0", "GOWORK=off", "GOPROXY=off")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	program, err := os.ReadFile(filepath.Join(dir, "fixture"))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"path\tserv-mgr", "GOARCH=" + runtime.GOARCH, "GOOS=linux"} {
		wrong := bytes.ReplaceAll(program, []byte(field), bytes.Repeat([]byte{'?'}, len(field)))
		if checkProgram(bytes.NewReader(wrong), uint64(len(wrong))) == nil {
			t.Fatalf("accepted program without %q", field)
		}
	}
	body := updateZip(t, program, "serv-mgr", "README.md")
	exe, running := oldProgram(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := installUpdate(ctx, exe, running, bytes.NewReader(body)); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled update", err)
	}
	_, other := oldProgram(t)
	if err := installUpdate(t.Context(), exe, other, bytes.NewReader(body)); err == nil {
		t.Fatal("replaced an externally changed program")
	}
	assertProgram(t, exe, []byte("old"))
	if err := installUpdate(t.Context(), exe, running, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	assertProgram(t, exe, program)
	st, err := os.Stat(exe)
	if err != nil || st.Mode().Perm() != running.Mode().Perm() || os.SameFile(st, running) {
		t.Fatal("expected a new file with the original permissions", err)
	}
}

func TestUpdateErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
		hint string
	}{
		{&http.MaxBytesError{Limit: maxArchive}, 413, "32 MiB"},
		{io.ErrUnexpectedEOF, 408, "上传中断"},
		{os.ErrPermission, 500, "写入权限"},
	} {
		w := httptest.NewRecorder()
		updateError(w, tc.err)
		if w.Code != tc.code || !bytes.Contains(w.Body.Bytes(), []byte(tc.hint)) {
			t.Fatalf("unexpected update error: %d %s", w.Code, w.Body)
		}
	}
}

func TestUpdateRoutes(t *testing.T) {
	f := stub(t)
	mux := http.NewServeMux()
	f.m.Register(mux, "v1.2.3")
	request := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	var info struct {
		Version   string
		MaxBytes  int64
		Supported bool
	}
	w := request("GET", "/api/update")
	if json.Unmarshal(w.Body.Bytes(), &info) != nil || info.Version != "v1.2.3" || info.MaxBytes != maxArchive || info.Supported != (runtime.GOOS == "linux") {
		t.Fatal(w.Body)
	}
	if request("POST", "/api/update").Code != 400 {
		t.Fatal("accepted unconfirmed update")
	}
	close(f.m.handoff)
	if request("POST", "/api/update?confirm=1").Code != 409 {
		t.Fatal("accepted update during handoff")
	}
	f = stub(t)
	close(f.m.updated)
	if f.post(`{"action":"install","confirm":true}`) != 409 {
		t.Fatal("accepted a service change during restart")
	}
}
