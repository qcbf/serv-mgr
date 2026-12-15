package panel

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"net"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"serv-mgr/internal/httpx"
)

const cookieName = "servmgr_session"

type session struct {
	id, csrf string
	ctx      context.Context
	cancel   context.CancelFunc
	created  time.Time
	expires  int64
	timer    *time.Timer
}
type failure struct {
	first time.Time
	count int
}

type App struct {
	mu        sync.Mutex
	db        *sql.DB
	ctx       context.Context
	config    Config
	hash      []byte
	initial   string
	Generated bool
	Address   string
	sessions  map[string]*session
	failures  map[string]failure
	checks    chan struct{}
	terminals map[*terminal]struct{}
}

func New(ctx context.Context, db *sql.DB, dir string, reset bool) (*App, error) {
	a := &App{ctx: ctx, db: db, sessions: make(map[string]*session), failures: make(map[string]failure),
		checks: make(chan struct{}, 1), terminals: make(map[*terminal]struct{})}
	if err := a.load(dir, reset); err != nil {
		return nil, err
	}
	context.AfterFunc(ctx, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		for _, s := range a.sessions {
			a.revoke(s)
		}
	})
	return a, nil
}

func (a *App) revoke(s *session) {
	delete(a.sessions, s.id)
	if s.timer != nil {
		s.timer.Stop()
	}
	s.cancel()
}

// Renew a session in place so its existing terminal connections stay open.
// Caller holds a.mu. Zero means no server-side expiration.
func (a *App) renew(w http.ResponseWriter, r *http.Request, s *session) {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	expires := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	s.expires = 0
	if a.config.Hours > 0 {
		d := timerDuration(a.config.Hours, time.Hour)
		expires = time.Now().Add(d)
		s.expires = expires.Unix()
		var timer *time.Timer
		timer = time.AfterFunc(d, func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if s.timer == timer && a.sessions[s.id] == s {
				a.revoke(s)
			}
		})
		s.timer = timer
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.id, Path: "/", HttpOnly: true, Secure: r.TLS != nil || strings.HasPrefix(r.Header.Get("Origin"), "https://"), SameSite: http.SameSiteStrictMode, Expires: expires})
}

func (a *App) find(r *http.Request) *session {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[c.Value]
	if s != nil && s.ctx.Err() != nil {
		a.revoke(s)
		return nil
	}
	return s
}

func expireCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", HttpOnly: true, MaxAge: -1, SameSite: http.SameSiteStrictMode})
}

func (a *App) verify(w http.ResponseWriter, r *http.Request, password string) bool {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	select {
	case a.checks <- struct{}{}:
		defer func() { <-a.checks }()
	case <-r.Context().Done():
		return false
	}
	now := time.Now()
	a.mu.Lock()
	for ip, f := range a.failures {
		if now.Sub(f.first) >= time.Minute {
			delete(a.failures, ip)
		}
	}
	hash := a.hash
	f := a.failures[host]
	blocked := a.config.LoginAttempts > 0 && f.count >= a.config.LoginAttempts
	a.mu.Unlock()
	if blocked {
		httpx.Error(w, 429, "尝试次数过多，请在一分钟后重试")
		return false
	}
	var ok bool
	if digest, prefixed := bytes.CutPrefix(hash, []byte(prehash)); prefixed {
		ok = bcrypt.CompareHashAndPassword(digest, passwordDigest(password)) == nil
	} else {
		ok = len(password) <= 72 && bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !ok || !bytes.Equal(hash, a.hash) {
		if f.count == 0 {
			f.first = now
		}
		if a.config.LoginAttempts > 0 {
			f.count++
			a.failures[host] = f
		}
		httpx.Error(w, 401, "密码错误")
		return false
	}
	delete(a.failures, host)
	return true
}

func (a *App) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password string }
	if !httpx.Decode(w, r, &in) {
		return
	}
	a.mu.Lock()
	hash := a.hash
	a.mu.Unlock()
	if !a.verify(w, r, in.Password) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !bytes.Equal(hash, a.hash) {
		httpx.Error(w, 401, "密码已变更，请重试")
		return
	}
	if c, err := r.Cookie(cookieName); err == nil {
		if old := a.sessions[c.Value]; old != nil {
			a.revoke(old)
		}
	}
	if limit := a.config.SessionLimit; limit > 0 && len(a.sessions) >= limit {
		active := make([]*session, 0, len(a.sessions))
		for _, s := range a.sessions {
			active = append(active, s)
		}
		slices.SortFunc(active, func(a, b *session) int { return a.created.Compare(b.created) })
		for _, s := range active[:len(active)-limit+1] {
			a.revoke(s)
		}
	}
	ctx, cancel := context.WithCancel(a.ctx)
	s := &session{id: secret(), csrf: secret(), ctx: ctx, cancel: cancel, created: time.Now()}
	a.sessions[s.id] = s
	a.renew(w, r, s)
	httpx.JSON(w, map[string]any{"home": a.config.Home})
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	// Reverse proxies must preserve Host. Never trust forwarded client addresses.
	return origin == "https://"+r.Host || (r.TLS == nil && origin == "http://"+r.Host)
}

func (a *App) Handler(mux *http.ServeMux) http.Handler {
	mux.HandleFunc("POST /api/settings", a.update)
	mux.HandleFunc("POST /api/password", a.password)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodPost && !sameOrigin(r) {
			httpx.Error(w, 403, "请通过同源页面访问，反向代理需保留 Host")
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/login" {
			a.login(w, r)
			return
		}
		s := a.find(r)
		if r.Method == http.MethodGet && r.URL.Path == "/api/session" {
			cfg := a.Config()
			info := map[string]any{"authenticated": s != nil, "name": cfg.Name}
			if s != nil {
				info["csrf"], info["config"], info["address"] = s.csrf, cfg, a.Address
				a.mu.Lock()
				info["platform"], info["expires"] = runtime.GOOS, s.expires
				a.mu.Unlock()
				_, err := os.Stat(a.initial)
				info["initial"] = err == nil
				info["hostname"], _ = os.Hostname()
			}
			httpx.JSON(w, info)
			return
		}
		if s == nil {
			httpx.Error(w, 401, "登录已过期")
			return
		}
		if r.Method != http.MethodGet && subtle.ConstantTimeCompare([]byte(s.csrf), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
			httpx.Error(w, 403, "会话校验已过期，请刷新页面")
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/logout" {
			a.mu.Lock()
			a.revoke(s)
			a.mu.Unlock()
			expireCookie(w)
			httpx.JSON(w, map[string]bool{"ok": true})
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/terminal" {
			a.connect(w, r, s)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
