package panel

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

func testPanel(t *testing.T) (*App, http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	a, err := New(t.Context(), db, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(a.initial)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(a.hash, bytes.TrimSpace(b)) {
		t.Fatal("plaintext administrator password persisted")
	}
	return a, a.Handler(http.NewServeMux()), strings.TrimSpace(string(b))
}

func request(h http.Handler, url, body, origin, csrf string, c *http.Cookie) *httptest.ResponseRecorder {
	method := http.MethodGet
	if body != "" {
		method = http.MethodPost
	}
	r := httptest.NewRequest(method, "https://localhost"+url, strings.NewReader(body))
	if c != nil {
		r.AddCookie(c)
	}
	r.Header.Set("Origin", origin)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", csrf)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const local = "https://localhost"

func signIn(t *testing.T, h http.Handler, pw string) (*http.Cookie, string) {
	t.Helper()
	w := request(h, "/api/login", `{"password":"`+pw+`"}`, local, "", nil)
	if w.Code != 200 {
		t.Fatalf("login status %d %s", w.Code, w.Body)
	}
	c := w.Result().Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
		t.Fatal("unsafe cookie")
	}
	w = request(h, "/api/session", "", "", "", c)
	var state struct {
		CSRF          string
		Authenticated bool
	}
	if json.Unmarshal(w.Body.Bytes(), &state) != nil || !state.Authenticated || len(state.CSRF) < 32 {
		t.Fatal("missing authenticated session")
	}
	return c, state.CSRF
}

func TestNewDefaultsAndExplicitReset(t *testing.T) {
	a, h, pw := testPanel(t)
	if !a.Generated || len(pw) != 32 || a.Config().Port != 19800 || a.Config().Bind != "0.0.0.0" {
		t.Fatal("unexpected first-run credentials or address")
	}
	if _, _, another := testPanel(t); pw == another {
		t.Fatal("new installations shared a password")
	}
	if request(h, "/api/login", `{"password":"admin"}`, local, "", nil).Code != 401 {
		t.Fatal("legacy default password accepted on a fresh install")
	}
	signIn(t, h, pw)
	dir := filepath.Dir(a.initial)
	restarted, err := New(t.Context(), a.db, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.Generated {
		t.Fatal("reported a new password on ordinary restart")
	}
	if b, err := os.ReadFile(a.initial); err != nil || strings.TrimSpace(string(b)) != pw {
		t.Fatal("initial password file changed on restart")
	}
	signIn(t, restarted.Handler(http.NewServeMux()), pw)
	reset, err := New(t.Context(), a.db, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(reset.initial)
	if err != nil {
		t.Fatal(err)
	}
	fresh := strings.TrimSpace(string(b))
	if !reset.Generated || len(fresh) != 32 || fresh == pw {
		t.Fatal("reset must generate a new password")
	}
	restored, err := New(t.Context(), a.db, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	handler := restored.Handler(http.NewServeMux())
	if request(handler, "/api/login", `{"password":"`+pw+`"}`, local, "", nil).Code != 401 {
		t.Fatal("initial password accepted after reset")
	}
	signIn(t, handler, fresh)
}

func TestSessionBoundary(t *testing.T) {
	a, h, pw := testPanel(t)
	for _, path := range []string{"/api/monitor/now", "/api/terminal", "/api/system/files", "/api/docker/containers", "/api/sites/list"} {
		if w := request(h, path, "", "", "", nil); w.Code != 401 {
			t.Errorf("unauthenticated %s = %d", path, w.Code)
		}
	}
	if w := request(h, "/api/login", `{"password":"`+pw+`"}`, "https://other.local", "", nil); w.Code != 403 {
		t.Fatal(w.Code)
	}
	c, token := signIn(t, h, pw)
	for _, x := range [][2]string{{local, ""}, {local, "invalid"}, {"https://other.local", token}, {"", token}} {
		if w := request(h, "/api/logout", "{}", x[0], x[1], c); w.Code != 403 {
			t.Fatal("missing CSRF rejection", w.Code)
		}
	}
	if w := request(h, "/api/terminal", "", local, "", c); w.Code != 403 {
		t.Fatal("missing WebSocket token accepted")
	}
	s := a.sessions[c.Value]
	if w := request(h, "/api/logout", "{}", local, token, c); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if s.ctx.Err() == nil {
		t.Fatal("logout must cancel active shells")
	}
	if w := request(h, "/api/system/files", "", "", "", c); w.Code != 401 {
		t.Fatal("logged out cookie was reused")
	}
}

func TestChangePasswordRevokesSessions(t *testing.T) {
	a, h, pw := testPanel(t)
	c, token := signIn(t, h, pw)
	another, _ := signIn(t, h, pw)
	s := a.sessions[another.Value]
	if w := request(h, "/api/password", `{"current":"bad","password":"longer-password-123"}`, local, token, c); w.Code != 401 {
		t.Fatal(w.Code)
	}
	w := request(h, "/api/password", `{"current":"`+pw+`","password":"longer-password-123"}`, local, token, c)
	if w.Code != 200 || len(a.sessions) > 0 || s.ctx.Err() == nil {
		t.Fatal("password change did not log out all sessions", w.Code)
	}
	if _, err := os.Stat(a.initial); !os.IsNotExist(err) {
		t.Fatal("bootstrap password file still exists")
	}
	if request(h, "/api/login", `{"password":"`+pw+`"}`, local, "", nil).Code != 401 {
		t.Fatal("old password accepted")
	}
	signIn(t, h, "longer-password-123")
}

func TestSettingsValidationAndPersistence(t *testing.T) {
	a, h, pw := testPanel(t)
	c, token := signIn(t, h, pw)
	cfg := a.Config()
	for _, bad := range []string{"//example.org", "/unknown", "javascript:alert(1)"} {
		cfg.Home = bad
		data, _ := json.Marshal(cfg)
		if request(h, "/api/settings", string(data), local, token, c).Code != 400 {
			t.Fatal("unsafe default page", bad)
		}
	}
	cfg.Home = "/terminal/shell"
	cfg.Port = 14007
	cfg.Bind = "127.0.0.1"
	cfg.Name = "测试服务器"
	cfg.Terminal = false
	ctx, stop := context.WithCancel(t.Context())
	a.terminals[&terminal{stop}] = struct{}{}
	data, _ := json.Marshal(cfg)
	if w := request(h, "/api/settings", string(data), local, token, c); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if ctx.Err() == nil {
		t.Fatal("terminal disable did not close shells")
	}
	b, err := New(t.Context(), a.db, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	if b.Config() != cfg || b.Generated {
		t.Fatal("settings lost on restart")
	}
}

func TestLoginLimit(t *testing.T) {
	_, h, _ := testPanel(t)
	for i := 0; i < 6; i++ {
		expected := 401
		if i == 5 {
			expected = 429
		}
		if w := request(h, "/api/login", `{"password":"bad"}`, local, "", nil); w.Code != expected {
			t.Fatal(w.Code)
		}
	}
}

func TestAdjustableLimitsAndExpiry(t *testing.T) {
	a, h, pw := testPanel(t)
	c, csrf := signIn(t, h, pw)
	s := a.sessions[c.Value]
	post := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		w := request(h, "/api/settings", body, local, csrf, c)
		if w.Code != 200 {
			t.Fatalf("settings returned %d: %s", w.Code, w.Body)
		}
		return w
	}
	w := post(`{"hours":8760,"idleMinutes":99999,"terminalLimit":100,"home":"/terminal/settings"}`)
	if s.timer == nil || s.expires != w.Result().Cookies()[0].Expires.Unix() || a.Config().Hours != 8760 {
		t.Fatal("current session did not pick up the extended expiry")
	}
	post(`{"hours":0,"loginAttempts":0,"sessionLimit":0,"idleMinutes":0,"terminalLimit":0}`)
	if s.timer != nil || s.expires != 0 || s.ctx.Err() != nil || a.Config().Home != "/terminal/settings" {
		t.Fatal("unlimited session not applied")
	}
	restored, err := New(t.Context(), a.db, t.TempDir(), false)
	if err != nil || restored.Config() != a.Config() {
		t.Fatal("zero settings lost on restart", err)
	}
	for i := 0; i < 7; i++ {
		if w := request(h, "/api/login", `{"password":"bad"}`, local, "", nil); w.Code != 401 {
			t.Fatal("unexpected login limit", w.Code)
		}
	}
	other, _ := signIn(t, h, pw)
	if a.sessions[other.Value].timer != nil {
		t.Fatal("timer installed for unlimited session")
	}
	post(`{"hours":24,"sessionLimit":1}`)
	if s.timer == nil || s.expires == 0 {
		t.Fatal("expiry not restored")
	}
	signIn(t, h, pw)
	if len(a.sessions) != 1 || s.ctx.Err() == nil {
		t.Fatal("session policy not applied")
	}
	for _, bad := range []string{`{"hours":-1}`, `{"idleMinutes":-1}`, `{"sessionLimit":-2}`} {
		current, token := signIn(t, h, pw)
		if request(h, "/api/settings", bad, local, token, current).Code != 400 {
			t.Fatal("accepted invalid setting", bad)
		}
	}
}

func TestPasswordChoiceAndLegacyBcrypt(t *testing.T) {
	a, h, _ := testPanel(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("legacy"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	a.hash = hash
	pw := "legacy"
	for _, next := range []string{"x", strings.Repeat("密", 40) + "a"} {
		c, token := signIn(t, h, pw)
		body, _ := json.Marshal(map[string]string{"current": pw, "password": next})
		if w := request(h, "/api/password", string(body), local, token, c); w.Code != 200 {
			t.Fatal(w.Code)
		}
		pw = next
	}
	if request(h, "/api/login", `{"password":"`+strings.Repeat("密", 40)+`b"}`, local, "", nil).Code != 401 {
		t.Fatal("suffix past 72 bytes was ignored")
	}
	signIn(t, h, pw)
}
