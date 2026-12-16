package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLoginProtection(t *testing.T) {
	a, h, pw := testPanel(t)
	cookie, csrf := signIn(t, h, pw)
	for _, body := range []string{`{"loginBanMinutes":0}`, `{"loginWindowMinutes":-1}`, `{"trustedProxy":"*"}`} {
		if request(h, "/api/settings", body, local, csrf, cookie).Code != 400 {
			t.Fatal(body)
		}
	}
	if request(h, "/api/settings", `{"loginAttempts":2,"loginWindowMinutes":5,"loginBanMinutes":30}`, local, csrf, cookie).Code != 200 {
		t.Fatal("config")
	}
	const ip = "192.0.2.1"
	a.recordFailure(ip, time.Now().Add(-6*time.Minute))
	bad := func() {
		if request(h, "/api/login", `{"password":"wrong"}`, local, "", nil).Code != 401 {
			t.Fatal("first failure")
		}
	}
	bad()
	if a.failures[ip].count != 1 {
		t.Fatal("window not reset")
	}
	signIn(t, h, pw)
	if len(a.failures) != 0 {
		t.Fatal("success must clear counter")
	}
	bad()
	bad()
	blocked := func(h http.Handler) {
		w := request(h, "/api/login", `{"password":"`+pw+`"}`, local, "", nil)
		if w.Code != 429 || w.Header().Get("Retry-After") == "" {
			t.Fatal("ban missing", w.Code)
		}
	}
	blocked(h)
	restored, err := New(t.Context(), a.db, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	blocked(restored.Handler(http.NewServeMux()))
	var list struct {
		Items []struct {
			IP    string
			Until int64
		}
	}
	w := request(h, "/api/login-bans", "", "", "", cookie)
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].IP != ip || time.Until(time.UnixMilli(list.Items[0].Until)) < 29*time.Minute {
		t.Fatal(w.Body)
	}
	payload, _ := json.Marshal(list.Items[0])
	if request(h, "/api/login-bans", string(payload), local, "", cookie).Code != 403 {
		t.Fatal("CSRF missing")
	}
	if request(h, "/api/login-bans", string(payload), local, csrf, cookie).Code != 200 {
		t.Fatal("unlock")
	}
	signIn(t, h, pw)
	bad()
	bad()
	a.expireFailures(time.Now().Add(31 * time.Minute))
	signIn(t, h, pw)
}

func TestTrustedLoginIP(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "[::ffff:192.0.2.6]:80"
	r.Header.Set("X-Real-IP", "2001:db8::42")
	r.Header.Set("X-Forwarded-For", "10.0.0.1")
	if loginIP(r, "") != "192.0.2.6" || loginIP(r, "127.0.0.1") != "192.0.2.6" || loginIP(r, "192.0.2.6") != "2001:db8::42" {
		t.Fatal("invalid peer trust")
	}
	r.Header.Add("X-Real-IP", "198.51.100.5")
	if loginIP(r, "192.0.2.6") != "192.0.2.6" {
		t.Fatal("accepted ambiguous IP")
	}
}
