package system

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only use a private temporary directory. Do not modify service or system settings.
func TestLinuxFilesHTTP(t *testing.T) {
	base := t.TempDir()
	if !validPath(base) {
		t.Skip("temp directory is a protected virtual path")
	}
	mux := http.NewServeMux()
	if err := Register(context.Background(), mux, nil); err != nil {
		t.Fatal(err)
	}
	do := func(method, endpoint, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/system/"+endpoint, strings.NewReader(body))
		if endpoint == "files" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, endpoint, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	changeFile := func(c change, status int) {
		t.Helper()
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		do("POST", "files", string(b), status)
	}
	dir := filepath.Join(base, "files")
	path := filepath.Join(dir, "hello.txt")
	changeFile(change{Action: "mkdir", Path: dir}, 400)
	changeFile(change{Action: "mkdir", Path: dir, Confirm: true}, 200)
	check := "upload?path=" + url.QueryEscape(path)
	upload := check + "&confirm=1"
	overwriteVersion := func() string {
		t.Helper()
		body := do("GET", check, "", 200)
		var result struct{ Overwrite string }
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			t.Fatalf("invalid upload check %q: %v", body, err)
		}
		return result.Overwrite
	}
	if version := overwriteVersion(); version != "" {
		t.Fatalf("new file requires overwrite confirmation: %q", version)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("check created a file: %v", err)
	}
	do("POST", upload+"&mode=644", "sample", 200)
	version := overwriteVersion()
	if version == "" {
		t.Fatal("existing file did not require overwrite confirmation")
	}
	do("POST", upload, "replace", 409)
	download := "download?path=" + url.QueryEscape(path)
	if body := do("GET", download, "", 200); body != "sample" {
		t.Fatalf("unconfirmed upload changed contents to %q", body)
	}
	confirmed := upload + "&overwrite=" + url.QueryEscape(version)
	do("POST", confirmed, "replace", 200)
	do("POST", confirmed, "stale overwrite", 409)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0644 {
		t.Fatal("overwrite did not preserve permissions", err)
	}
	partial := io.MultiReader(strings.NewReader("partial"), brokenReader{})
	w := httptest.NewRecorder()
	confirmed = upload + "&overwrite=" + url.QueryEscape(overwriteVersion())
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/system/"+confirmed, partial))
	if w.Code != 400 {
		t.Fatalf("interrupted upload returned %d: %s", w.Code, w.Body)
	}
	content := do("GET", "text?path="+url.QueryEscape(path), "", 200)
	var doc struct{ Version, Content string }
	if json.Unmarshal([]byte(content), &doc) != nil || doc.Content != "replace" || doc.Version == "" {
		t.Fatalf("invalid response %q", content)
	}
	edit := change{Action: "save", Path: path, Value: "changed", Version: doc.Version, Confirm: true}
	changeFile(edit, 200)
	changeFile(edit, 400)
	if body := do("GET", download, "", 200); body != "changed" {
		t.Fatalf("download %q", body)
	}
	if err := os.Symlink(dir, filepath.Join(base, "alias")); err != nil {
		t.Fatal(err)
	}
	do("GET", "files?path="+url.QueryEscape(filepath.Join(base, "alias")), "", 400)
	shortcut := filepath.Join(dir, "shortcut")
	if err := os.Symlink(path, shortcut); err != nil {
		t.Fatal(err)
	}
	do("GET", "text?path="+url.QueryEscape(shortcut), "", 400)
	for _, target := range []string{dir, shortcut} {
		endpoint := "upload?path=" + url.QueryEscape(target)
		do("GET", endpoint, "", 400)
		do("POST", endpoint+"&confirm=1", "replace", 400)
	}
	if link, err := os.Readlink(shortcut); err != nil || link != path {
		t.Fatalf("upload changed symlink: %q, %v", link, err)
	}
	do("GET", "download?path="+url.QueryEscape("/proc/self/status"), "", 400)
	listing := do("GET", "files?q=hello&path="+url.QueryEscape(dir), "", 200)
	var result struct {
		Entries []struct{ Name, Version string }
	}
	if json.Unmarshal([]byte(listing), &result) != nil || len(result.Entries) != 1 || result.Entries[0].Name != "hello.txt" {
		t.Fatalf("invalid listing %q", listing)
	}
	nonEmpty := filepath.Join(base, "non-empty")
	if err := os.MkdirAll(filepath.Join(nonEmpty, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, "nested", "file.txt"), []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	nonEmptyInfo, err := os.Stat(nonEmpty)
	if err != nil {
		t.Fatal(err)
	}
	changeFile(change{Action: "remove", Path: nonEmpty, Version: revision(nonEmptyInfo), Confirm: true}, 200)
	if _, err := os.Stat(nonEmpty); !os.IsNotExist(err) {
		t.Fatalf("non-empty directory was not removed recursively: %v", err)
	}
	changeFile(change{Action: "remove", Path: path, Version: result.Entries[0].Version, Confirm: true}, 200)
	do("POST", upload+"&mode=644", "web", 200)
	info, err = os.Stat(path)
	if err != nil || info.Mode().Perm() != 0644 {
		t.Fatal("wrong web file permissions", err)
	}
	chmod := change{Action: "chmod", Path: path, Version: revision(info), Confirm: true, Value: "600"}
	changeFile(chmod, 200)
	changeFile(chmod, 400)
	info, err = os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("mode unchanged", err)
	}
	move := change{Action: "rename", Path: path, Version: revision(info), Confirm: true}
	for _, name := range []string{"", "..", "../escape", "shortcut"} {
		move.Name = name
		changeFile(move, 400)
	}
	move.Name = "renamed"
	changeFile(move, 200)
	if b, err := os.ReadFile(filepath.Join(dir, "renamed")); err != nil || string(b) != "web" {
		t.Fatal("rename lost the file", err)
	}
	zero, err := os.Open("/dev/zero")
	if err != nil {
		t.Fatal(err)
	}
	defer zero.Close()
	const largeSize = 17 << 20
	req := httptest.NewRequest("POST", "/api/system/"+upload, io.LimitReader(zero, largeSize))
	req.ContentLength = largeSize
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	info, err = os.Stat(path)
	if err != nil || response.Code != 200 || info.Size() != largeSize || info.Mode().Perm() != 0600 {
		t.Fatalf("streamed upload failed: %v, %d %s", err, response.Code, response.Body)
	}
	do("POST", upload+"&overwrite="+url.QueryEscape(overwriteVersion()), "after large upload", 200)
	if body := do("GET", download, "", 200); body != "after large upload" {
		t.Fatalf("overwritten download %q", body)
	}
}
