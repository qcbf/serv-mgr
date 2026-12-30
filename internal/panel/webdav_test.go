package panel

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebDAVListenValidation(t *testing.T) {
	for _, value := range []string{"127.0.0.1:1111", "0.0.0.0:19801", "[::1]:1111"} {
		if !validWebDAVListen(value) {
			t.Errorf("valid WebDAV listen address rejected: %q", value)
		}
	}
	for _, value := range []string{"127.0.0.1", "127.0.0.1:0", "127.0.0.1:65536", ":1111", "localhost:1111"} {
		if validWebDAVListen(value) {
			t.Errorf("invalid WebDAV listen address accepted: %q", value)
		}
	}
	for _, value := range []string{"127.0.0.1:19801/webdav", "127.0.0.1:19801/webdav/"} {
		if got := normalizeWebDAVListen(value); got != "127.0.0.1:19801" {
			t.Errorf("WebDAV listen address was not normalized: %q -> %q", value, got)
		}
	}
}

func webDAVRequest(h http.Handler, method, path, user, password, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://example.test"+path, strings.NewReader(body))
	if user != "" {
		r.SetBasicAuth(user, password)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestWebDAVAuthenticationAndFileOperations(t *testing.T) {
	a, h, _ := testPanel(t)
	secret, err := os.ReadFile(a.webdavPasswordFile)
	if err != nil {
		t.Fatal(err)
	}
	password := strings.TrimSpace(string(secret))
	if w := webDAVRequest(h, http.MethodOptions, "/webdav/", "", "", ""); w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("missing WebDAV challenge: %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	if w := webDAVRequest(h, http.MethodOptions, "/webdav/", webDAVUser, "wrong", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong WebDAV password accepted: %d", w.Code)
	}
	if w := webDAVRequest(h, http.MethodOptions, "/webdav/", webDAVUser, password, ""); w.Code != http.StatusOK || w.Header().Get("DAV") != "1, 2" {
		t.Fatalf("WebDAV OPTIONS failed: %d %q", w.Code, w.Header().Get("DAV"))
	}
	if w := webDAVRequest(a.WebDAVHandler(), http.MethodOptions, "/webdav/", webDAVUser, password, ""); w.Code != http.StatusOK {
		t.Fatalf("dedicated WebDAV handler failed: %d %s", w.Code, w.Body.String())
	}
	if w := webDAVRequest(h, "PROPFIND", "/webdav/", webDAVUser, password, ""); w.Code != 207 {
		t.Fatalf("WebDAV root listing failed: %d %s", w.Code, w.Body.String())
	}
	if w := webDAVRequest(h, http.MethodPut, "/webdav/hello.txt", webDAVUser, password, "hello webdav"); w.Code != http.StatusCreated {
		t.Fatalf("WebDAV PUT failed: %d %s", w.Code, w.Body.String())
	}
	if w := webDAVRequest(h, http.MethodGet, "/webdav/hello.txt", webDAVUser, password, ""); w.Code != http.StatusOK || w.Body.String() != "hello webdav" {
		t.Fatalf("WebDAV GET failed: %d %q", w.Code, w.Body.String())
	}
	if w := webDAVRequest(h, "MKCOL", "/webdav/sub", webDAVUser, password, ""); w.Code != http.StatusCreated {
		t.Fatalf("WebDAV MKCOL failed: %d %s", w.Code, w.Body.String())
	}
	copyRequest := httptest.NewRequest("COPY", "http://example.test/webdav/hello.txt", nil)
	copyRequest.SetBasicAuth(webDAVUser, password)
	copyRequest.Header.Set("Destination", "http://example.test/webdav/sub/copied.txt")
	copyResponse := httptest.NewRecorder()
	h.ServeHTTP(copyResponse, copyRequest)
	if copyResponse.Code != http.StatusCreated {
		t.Fatalf("WebDAV COPY failed: %d %s", copyResponse.Code, copyResponse.Body.String())
	}
	if w := webDAVRequest(h, http.MethodDelete, "/webdav/hello.txt", webDAVUser, password, ""); w.Code != http.StatusNoContent {
		t.Fatalf("WebDAV DELETE failed: %d %s", w.Code, w.Body.String())
	}
	if w := webDAVRequest(h, http.MethodGet, "/webdav/hello.txt", webDAVUser, password, ""); w.Code != http.StatusNotFound {
		t.Fatalf("deleted WebDAV file still served: %d", w.Code)
	}
	root := a.webdavRoot
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		t.Fatalf("WebDAV directory missing: %s %v", root, err)
	}
	data, err := os.ReadFile(root + string(os.PathSeparator) + "sub" + string(os.PathSeparator) + "copied.txt")
	if err != nil || string(data) != "hello webdav" {
		t.Fatalf("copied WebDAV file missing: %q %v", data, err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(outside+string(os.PathSeparator)+"secret.txt", []byte("outside"), 0600); err == nil {
		link := root + string(os.PathSeparator) + "outside"
		if err := os.Symlink(outside, link); err == nil {
			if w := webDAVRequest(h, http.MethodGet, "/webdav/outside/secret.txt", webDAVUser, password, ""); w.Code == http.StatusOK {
				t.Fatal("WebDAV followed a symlink outside its root")
			}
		}
	}
}

func TestWebDAVInfoRequiresPanelSession(t *testing.T) {
	_, h, password := testPanel(t)
	if w := request(h, "/api/webdav", "", "", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated WebDAV info returned %d", w.Code)
	}
	cookie, csrf := signIn(t, h, password)
	w := request(h, "/api/webdav", "", "", csrf, cookie)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"username":"webdav"`) || !strings.Contains(w.Body.String(), `"listen":"127.0.0.1:19801/webdav"`) || !strings.Contains(w.Body.String(), `"passwordSet":true`) {
		t.Fatalf("WebDAV info failed: %d %s", w.Code, w.Body.String())
	}
}

func TestWebDAVSettingsAreIndependent(t *testing.T) {
	a, h, panelPassword := testPanel(t)
	cookie, csrf := signIn(t, h, panelPassword)
	initial, err := os.ReadFile(a.webdavPasswordFile)
	if err != nil {
		t.Fatal(err)
	}
	initialPassword := strings.TrimSpace(string(initial))
	if initialPassword == panelPassword {
		t.Fatal("WebDAV password reused panel password")
	}
	share := filepath.Join(t.TempDir(), "share")
	preservePassword := map[string]any{
		"enabled":  true,
		"path":     a.Config().WebDAVPath,
		"username": webDAVUser,
		"listen":   "127.0.0.1:19801/webdav",
		"password": "",
	}
	body, _ := json.Marshal(preservePassword)
	if w := request(h, "/api/webdav", string(body), local, csrf, cookie); w.Code != http.StatusOK {
		t.Fatalf("empty WebDAV password did not preserve the current password: %d %s", w.Code, w.Body.String())
	}
	if w := webDAVRequest(h, http.MethodOptions, "/webdav/", webDAVUser, initialPassword, ""); w.Code != http.StatusOK {
		t.Fatalf("preserved WebDAV password failed: %d", w.Code)
	}
	if _, err := os.Stat(a.webdavPasswordFile); err != nil {
		t.Fatalf("preserving WebDAV password removed the initial password file: %v", err)
	}
	change := map[string]any{
		"enabled":  true,
		"path":     share,
		"username": "files",
		"listen":   "127.0.0.1:1111/webdav",
		"password": "webdav-secret-123",
	}
	body, _ = json.Marshal(change)
	if w := request(h, "/api/webdav", string(body), local, csrf, cookie); w.Code != http.StatusOK {
		t.Fatalf("WebDAV settings update failed: %d %s", w.Code, w.Body.String())
	}
	if w := webDAVRequest(h, http.MethodOptions, "/webdav/", webDAVUser, initialPassword, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("old WebDAV password remained valid: %d", w.Code)
	}
	if w := webDAVRequest(h, http.MethodOptions, "/webdav/", "files", "webdav-secret-123", ""); w.Code != http.StatusOK {
		t.Fatalf("new WebDAV credentials failed: %d %s", w.Code, w.Body.String())
	}
	if w := webDAVRequest(h, http.MethodOptions, "/webdav/", "files", panelPassword, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("panel password accepted by WebDAV: %d", w.Code)
	}
	if _, err := os.Stat(a.webdavPasswordFile); !os.IsNotExist(err) {
		t.Fatalf("initial WebDAV password file was not removed: %v", err)
	}
	disable := map[string]any{"enabled": false, "path": share, "username": "files", "listen": "127.0.0.1:1111/webdav", "password": "webdav-secret-123"}
	body, _ = json.Marshal(disable)
	if w := request(h, "/api/webdav", string(body), local, csrf, cookie); w.Code != http.StatusOK {
		t.Fatalf("WebDAV disable failed: %d %s", w.Code, w.Body.String())
	}
	if w := webDAVRequest(h, http.MethodOptions, "/webdav/", "files", "webdav-secret-123", ""); w.Code != http.StatusNotFound {
		t.Fatalf("disabled WebDAV endpoint returned %d", w.Code)
	}
}

func TestWebDAVMultipleUsersHaveSeparateCredentialsAndRoots(t *testing.T) {
	a, h, panelPassword := testPanel(t)
	cookie, csrf := signIn(t, h, panelPassword)
	root := filepath.Join(t.TempDir(), "alice")
	body, _ := json.Marshal(map[string]any{
		"username": "alice",
		"path":     root,
		"password": "alice-secret-123",
	})
	response := request(h, "/api/webdav/users", string(body), local, csrf, cookie)
	if response.Code != http.StatusOK {
		t.Fatalf("adding WebDAV user failed: %d %s", response.Code, response.Body.String())
	}
	var info struct {
		Users []struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
		} `json:"users"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &info); err != nil || len(info.Users) != 2 {
		t.Fatalf("unexpected WebDAV user list: %s %v", response.Body.String(), err)
	}
	var aliceID int64
	for _, user := range info.Users {
		if user.Username == "alice" {
			aliceID = user.ID
		}
	}
	if aliceID == 0 {
		t.Fatal("new WebDAV user did not receive an id")
	}
	if w := webDAVRequest(h, http.MethodPut, "/webdav/alice.txt", "alice", "alice-secret-123", "alice file"); w.Code != http.StatusCreated {
		t.Fatalf("alice WebDAV PUT failed: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "alice.txt")); err != nil {
		t.Fatalf("alice file was not written to her root: %v", err)
	}
	if w := webDAVRequest(h, http.MethodGet, "/webdav/alice.txt", webDAVUser, strings.TrimSpace(readWebDAVPassword(t, a)), ""); w.Code != http.StatusNotFound {
		t.Fatalf("default user could read alice's root: %d", w.Code)
	}
	if w := webDAVRequest(h, http.MethodOptions, "/webdav/", "alice", "wrong", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("alice accepted a wrong password: %d", w.Code)
	}
	update, _ := json.Marshal(map[string]any{
		"id":       aliceID,
		"username": "alice",
		"path":     root,
		"password": "alice-secret-456",
	})
	if response = request(h, "/api/webdav/users", string(update), local, csrf, cookie); response.Code != http.StatusOK {
		t.Fatalf("updating WebDAV user failed: %d %s", response.Code, response.Body.String())
	}
	if w := webDAVRequest(h, http.MethodOptions, "/webdav/", "alice", "alice-secret-123", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("old alice password remained valid: %d", w.Code)
	}
	if w := webDAVRequest(h, http.MethodOptions, "/webdav/", "alice", "alice-secret-456", ""); w.Code != http.StatusOK {
		t.Fatalf("new alice password failed: %d", w.Code)
	}
	remove, _ := json.Marshal(map[string]any{"action": "delete", "id": aliceID})
	if response = request(h, "/api/webdav/users", string(remove), local, csrf, cookie); response.Code != http.StatusConflict {
		t.Fatalf("non-empty WebDAV directory did not require confirmation: %d %s", response.Code, response.Body.String())
	}
	keepPath, _ := json.Marshal(map[string]any{"action": "delete", "id": aliceID, "deletePath": false})
	if response = request(h, "/api/webdav/users", string(keepPath), local, csrf, cookie); response.Code != http.StatusOK {
		t.Fatalf("deleting WebDAV user while keeping the directory failed: %d %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), `"pathRemoved":true`) {
		t.Fatal("keeping a non-empty WebDAV directory reported it as removed")
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("kept WebDAV directory was removed: %v", err)
	}
	if w := webDAVRequest(h, http.MethodOptions, "/webdav/", "alice", "alice-secret-456", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("deleted alice account remained valid: %d", w.Code)
	}
	if response = request(h, "/api/webdav/users", string(remove), local, csrf, cookie); response.Code != http.StatusNotFound {
		t.Fatalf("deleting the same WebDAV user returned %d", response.Code)
	}
	var remaining struct {
		Users []struct {
			ID int64 `json:"id"`
		} `json:"users"`
	}
	if response = request(h, "/api/webdav", "", "", "", cookie); response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &remaining) != nil || len(remaining.Users) != 1 {
		t.Fatalf("WebDAV user list was unavailable after deletion: %d %s", response.Code, response.Body.String())
	}
	last, _ := json.Marshal(map[string]any{"action": "delete", "id": remaining.Users[0].ID})
	if response = request(h, "/api/webdav/users", string(last), local, csrf, cookie); response.Code != http.StatusBadRequest {
		t.Fatalf("deleting the last WebDAV user returned %d %s", response.Code, response.Body.String())
	}
}

func TestWebDAVDeleteDirectoryConfirmation(t *testing.T) {
	_, h, panelPassword := testPanel(t)
	cookie, csrf := signIn(t, h, panelPassword)
	fullRoot := filepath.Join(t.TempDir(), "full")
	add := func(username, root string) int64 {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"username": username, "path": root, "password": username + "-secret-123"})
		response := request(h, "/api/webdav/users", string(body), local, csrf, cookie)
		if response.Code != http.StatusOK {
			t.Fatalf("adding WebDAV user failed: %d %s", response.Code, response.Body.String())
		}
		var info struct {
			Users []struct {
				ID       int64  `json:"id"`
				Username string `json:"username"`
			} `json:"users"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &info); err != nil {
			t.Fatal(err)
		}
		for _, user := range info.Users {
			if user.Username == username {
				return user.ID
			}
		}
		t.Fatalf("new WebDAV user %q was not returned", username)
		return 0
	}
	fullID := add("full", fullRoot)
	if err := os.WriteFile(filepath.Join(fullRoot, "keep-or-delete.txt"), []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	deleteRequest, _ := json.Marshal(map[string]any{"action": "delete", "id": fullID})
	if response := request(h, "/api/webdav/users", string(deleteRequest), local, csrf, cookie); response.Code != http.StatusConflict {
		t.Fatalf("non-empty directory deletion returned %d %s", response.Code, response.Body.String())
	}
	deleteRequest, _ = json.Marshal(map[string]any{"action": "delete", "id": fullID, "deletePath": true})
	response := request(h, "/api/webdav/users", string(deleteRequest), local, csrf, cookie)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"pathRemoved":true`) {
		t.Fatalf("confirmed directory deletion failed: %d %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(fullRoot); !os.IsNotExist(err) {
		t.Fatalf("confirmed WebDAV directory still exists: %v", err)
	}
	emptyRoot := filepath.Join(t.TempDir(), "empty")
	emptyID := add("empty", emptyRoot)
	deleteRequest, _ = json.Marshal(map[string]any{"action": "delete", "id": emptyID})
	response = request(h, "/api/webdav/users", string(deleteRequest), local, csrf, cookie)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"pathRemoved":true`) {
		t.Fatalf("empty directory deletion failed: %d %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(emptyRoot); !os.IsNotExist(err) {
		t.Fatalf("empty WebDAV directory still exists: %v", err)
	}
}

func readWebDAVPassword(t *testing.T, a *App) string {
	t.Helper()
	password, err := os.ReadFile(a.webdavPasswordFile)
	if err != nil {
		t.Fatal(err)
	}
	return string(password)
}

func TestWebDAVUsersSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	a, err := New(t.Context(), db, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	h := a.Handler(http.NewServeMux())
	panelPassword := strings.TrimSpace(readInitialPassword(t, a))
	cookie, csrf := signIn(t, h, panelPassword)
	root := filepath.Join(t.TempDir(), "bob")
	body, _ := json.Marshal(map[string]any{"username": "bob", "path": root, "password": "bob-secret-123"})
	if response := request(h, "/api/webdav/users", string(body), local, csrf, cookie); response.Code != http.StatusOK {
		t.Fatalf("adding persistent WebDAV user failed: %d %s", response.Code, response.Body.String())
	}
	restarted, err := New(t.Context(), db, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if w := webDAVRequest(restarted.WebDAVHandler(), http.MethodPut, "/webdav/restarted.txt", "bob", "bob-secret-123", "persisted"); w.Code != http.StatusCreated {
		t.Fatalf("persisted WebDAV credentials failed: %d %s", w.Code, w.Body.String())
	}
	if data, err := os.ReadFile(filepath.Join(root, "restarted.txt")); err != nil || string(data) != "persisted" {
		t.Fatalf("persisted WebDAV root was not used: %q %v", data, err)
	}
}

func readInitialPassword(t *testing.T, a *App) string {
	t.Helper()
	password, err := os.ReadFile(a.initial)
	if err != nil {
		t.Fatal(err)
	}
	return string(password)
}
