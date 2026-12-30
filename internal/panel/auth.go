package panel

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"golang.org/x/net/webdav"
	"serv-mgr/internal/httpx"
)

type failure struct {
	first time.Time
	count int
	until time.Time
}

type App struct {
	mu                 sync.Mutex
	db                 *sql.DB
	ctx                context.Context
	instance           string
	config             Config
	hash               []byte
	initial            string
	Generated          bool
	Address            string
	sessions           map[string]*session
	failures           map[string]failure
	checks             chan struct{}
	terminals          map[string]*terminal
	webdavRoot         string
	webdavHandler      *webdav.Handler
	webdavUsers        map[int64]*webDAVAccount
	webdavUsersByName  map[string]*webDAVAccount
	webdavAuth         [32]byte
	webdavHash         [32]byte
	webdavUntil        time.Time
	webdavPasswordHash []byte
	webdavPasswordFile string
	WebDAVGenerated    bool
}

func New(ctx context.Context, db *sql.DB, dir string, reset bool) (*App, error) {
	a := &App{ctx: ctx, db: db, instance: secret(), sessions: make(map[string]*session), failures: make(map[string]failure),
		checks: make(chan struct{}, 1), terminals: make(map[string]*terminal), webdavRoot: filepath.Join(dir, webDAVDirectory),
		webdavUsers: make(map[int64]*webDAVAccount), webdavUsersByName: make(map[string]*webDAVAccount)}
	if err := a.load(dir, reset); err != nil {
		return nil, err
	}
	if err := a.loadBans(reset); err != nil {
		return nil, err
	}
	if err := a.loadSessions(); err != nil {
		return nil, err
	}
	if err := a.initWebDAV(); err != nil {
		return nil, err
	}
	context.AfterFunc(ctx, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		for _, s := range a.sessions {
			a.dropSession(s)
		}
	})
	return a, nil
}

func (a *App) verify(w http.ResponseWriter, r *http.Request, password string) []byte {
	select {
	case a.checks <- struct{}{}:
		defer func() { <-a.checks }()
	case <-r.Context().Done():
		return nil
	}
	now := time.Now()
	a.mu.Lock()
	a.expireFailures(now)
	host := loginIP(r, a.config.TrustedProxy)
	hash := a.hash
	f := a.failures[host]
	a.mu.Unlock()
	if f.until.After(now) {
		blockedResponse(w, f.until, now)
		return nil
	}
	ok := passwordMatches(hash, password)
	a.mu.Lock()
	defer a.mu.Unlock()
	host = loginIP(r, a.config.TrustedProxy)
	if !ok || !bytes.Equal(hash, a.hash) {
		a.recordFailure(host, time.Now())
		httpx.Error(w, 401, "密码错误")
		return nil
	}
	delete(a.failures, host)
	return hash
}

func (a *App) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password string }
	if !httpx.Decode(w, r, &in) {
		return
	}
	hash := a.verify(w, r, in.Password)
	if hash == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !bytes.Equal(hash, a.hash) {
		httpx.Error(w, 401, "密码已变更，请重试")
		return
	}
	var previous *session
	if c, err := r.Cookie(cookieName); err == nil {
		previous = a.sessions[sessionID(c.Value)]
	}
	token := secret()
	s, err := a.createSession(r.Context(), token, previous)
	if err != nil {
		httpx.Error(w, 500, "无法保存登录会话")
		return
	}
	setSessionCookie(w, r, token, s.expires)
	httpx.JSON(w, map[string]any{"home": a.config.Home})
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	// Reverse proxies must preserve Host. Login IP policy is separate.
	return origin == "https://"+r.Host || (r.TLS == nil && origin == "http://"+r.Host)
}

func (a *App) Handler(mux *http.ServeMux) http.Handler {
	mux.HandleFunc("POST /api/settings", a.update)
	mux.HandleFunc("POST /api/password", a.password)
	mux.HandleFunc("GET /api/webdav", a.webdavInfo)
	mux.HandleFunc("POST /api/webdav", a.updateWebDAV)
	mux.HandleFunc("POST /api/webdav/users", a.updateWebDAVUser)
	mux.HandleFunc("GET /api/login-bans", a.bans)
	mux.HandleFunc("POST /api/login-bans", a.unban)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if isWebDAVPath(r.URL.Path) {
			a.serveWebDAV(w, r)
			return
		}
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
			info := map[string]any{"authenticated": s != nil, "name": cfg.Name, "instance": a.instance}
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
			defer a.mu.Unlock()
			if _, err := a.db.ExecContext(r.Context(), "DELETE FROM panel_sessions WHERE id=?", s.id); err != nil {
				httpx.Error(w, 500, "无法注销登录会话")
				return
			}
			a.dropSession(s)
			expireCookie(w)
			httpx.JSON(w, map[string]bool{"ok": true})
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/terminal" {
			a.connect(w, r, s)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/terminal/cwd" {
			a.terminalDirectory(w, r, s)
			return
		}
		if r.URL.Path == "/api/terminal/tmux" && (r.Method == http.MethodGet || r.Method == http.MethodPost) {
			a.manageTmux(w, r, s)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
