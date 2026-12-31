package panel

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
	"serv-mgr/internal/httpx"
)

type Config struct {
	Name               string `json:"name"`
	Bind               string `json:"bind"`
	Port               int    `json:"port"`
	Home               string `json:"home"`
	Hours              int    `json:"hours"`
	SessionLimit       int    `json:"sessionLimit"`
	LoginAttempts      int    `json:"loginAttempts"`
	LoginWindowMinutes int    `json:"loginWindowMinutes"`
	LoginBanMinutes    int    `json:"loginBanMinutes"`
	TrustedProxy       string `json:"trustedProxy"`
	Terminal           bool   `json:"terminal"`
	TerminalLimit      int    `json:"terminalLimit"`
	IdleMinutes        int    `json:"idleMinutes"`
	WebDAVEnabled      bool   `json:"webdavEnabled"`
	WebDAVPath         string `json:"webdavPath"`
	WebDAVUser         string `json:"webdavUser"`
	WebDAVListen       string `json:"webdavListen"`
}

var homes = map[string]bool{
	"/overview/status": true, "/overview/traffic": true, "/overview/pressure": true,
	"/docker/containers": true, "/docker/images": true, "/docker/volumes": true, "/docker/networks": true,
	"/sites/list": true, "/sites/certificates": true, "/sites/logs": true,
	"/terminal/shell": true, "/terminal/settings": true,
	"/system/host": true, "/system/files": true, "/system/network": true,
	"/system/ssh": true, "/system/fail2ban": true, "/system/swap": true,
	"/system/cleanup":   true,
	"/settings/general": true, "/settings/daemon": true, "/settings/monitor": true, "/settings/security": true,
	"/settings/webdav": true,
	"/settings/update": true,
}

func (c Config) valid() bool {
	return strings.TrimSpace(c.Name) != "" && net.ParseIP(c.Bind) != nil && c.Port > 0 && c.Port <= 65535 && homes[c.Home] &&
		c.Hours >= 0 && c.SessionLimit >= 0 && c.LoginAttempts >= 0 && c.TerminalLimit >= 0 && c.IdleMinutes >= 0 &&
		c.LoginWindowMinutes > 0 && c.LoginBanMinutes > 0 &&
		(c.TrustedProxy == "" || (net.ParseIP(c.TrustedProxy) != nil && !net.ParseIP(c.TrustedProxy).IsUnspecified())) &&
		validWebDAVPath(c.WebDAVPath) && validWebDAVUser(c.WebDAVUser) && validWebDAVListen(c.WebDAVListen)
}

func validWebDAVPath(value string) bool {
	if value == "" || !filepath.IsAbs(value) || filepath.Clean(value) != value || strings.ContainsRune(value, '\x00') || strings.ContainsFunc(value, unicode.IsControl) {
		return false
	}
	root := filepath.VolumeName(value) + string(filepath.Separator)
	return value != root
}

func validWebDAVUser(value string) bool {
	return value != "" && len(value) <= 128 && utf8.ValidString(value) && strings.TrimSpace(value) == value &&
		!strings.ContainsRune(value, ':') && !strings.ContainsFunc(value, unicode.IsControl)
}

func validWebDAVListen(value string) bool {
	host, port, err := net.SplitHostPort(value)
	if err != nil || host == "" || strings.TrimSpace(value) != value || net.ParseIP(host) == nil {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n > 0 && n <= 65535
}

// Very long durations must not wrap and expire immediately.
func timerDuration(n int, unit time.Duration) time.Duration {
	const maxDuration = time.Duration(1<<63 - 1)
	return min(time.Duration(n), maxDuration/unit) * unit
}

// Prefix new hashes so old bcrypt passwords still work. Pre-hashing makes
// every byte count even for passwords exceeding bcrypt's 72-byte limit.
const prehash = "sha256:"

func passwordDigest(password string) []byte {
	sum := sha256.Sum256([]byte(password))
	return []byte(base64.RawStdEncoding.EncodeToString(sum[:]))
}

func passwordHash(password string) ([]byte, error) {
	hash, err := bcrypt.GenerateFromPassword(passwordDigest(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	return append([]byte(prehash), hash...), nil
}

func secret() string {
	var data [24]byte
	_, _ = rand.Read(data[:])
	return base64.RawURLEncoding.EncodeToString(data[:])
}

// Only a new database or an explicit reset gets a new password.
func (a *App) load(dir string, reset bool) error {
	a.initial = filepath.Join(dir, "initial-password")
	if _, err := a.db.Exec(`CREATE TABLE IF NOT EXISTS panel (
 id INTEGER PRIMARY KEY CHECK(id=1), config BLOB NOT NULL, hash BLOB NOT NULL
 )`); err != nil {
		return err
	}
	if err := a.initSessions(); err != nil {
		return err
	}
	var data []byte
	// Preserve the existing policy when upgrading a database without these fields.
	a.config = Config{SessionLimit: 32, LoginAttempts: 5, LoginWindowMinutes: 1, LoginBanMinutes: 1,
		WebDAVEnabled: true, WebDAVPath: filepath.Join(dir, webDAVDirectory), WebDAVUser: webDAVUser, WebDAVListen: webDAVListen}
	err := a.db.QueryRow("SELECT config,hash FROM panel WHERE id=1").Scan(&data, &a.hash)
	if errors.Is(err, sql.ErrNoRows) {
		a.config.Name, a.config.Bind, a.config.Port = "ServMgr", "0.0.0.0", 19800
		a.config.Home, a.config.Hours = "/overview/status", 12
		a.config.Terminal, a.config.TerminalLimit, a.config.IdleMinutes = true, 4, 60
		data, _ = json.Marshal(a.config)
	} else if err != nil {
		return err
	} else {
		var legacy struct {
			PublicEnabled bool `json:"webdavPublicEnabled"`
		}
		_ = json.Unmarshal(data, &legacy)
		a.webdavLegacyPublic = legacy.PublicEnabled
		if json.Unmarshal(data, &a.config) != nil {
			return errors.New("面板配置无效")
		}
		if a.config.WebDAVPath == "" {
			a.config.WebDAVPath = filepath.Join(dir, webDAVDirectory)
		}
		if a.config.WebDAVUser == "" {
			a.config.WebDAVUser = webDAVUser
		}
		if a.config.WebDAVListen == "" {
			a.config.WebDAVListen = webDAVListen
		}
		if !a.config.valid() {
			return errors.New("面板配置无效")
		}
		normalized, _ := json.Marshal(a.config)
		if !bytes.Equal(normalized, data) {
			if _, err := a.db.Exec("UPDATE panel SET config=? WHERE id=1", normalized); err != nil {
				return err
			}
			data = normalized
		}
		if !reset {
			return nil
		}
	}
	password := secret()
	hash, err := passwordHash(password)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".initial-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = fmt.Fprintln(tmp, password)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(tmp.Name(), a.initial); err != nil {
		return err
	}
	_, err = a.db.Exec(`INSERT INTO panel(id,config,hash) VALUES(1,?,?)
 ON CONFLICT(id) DO UPDATE SET hash=excluded.hash`, data, hash)
	if err == nil {
		a.hash = hash
		a.Generated = true
	}
	return err
}

func (a *App) Config() Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.config
}

func (a *App) update(w http.ResponseWriter, r *http.Request) {
	cfg := a.Config()
	if !httpx.Decode(w, r, &cfg) {
		return
	}
	cfg.Name = strings.TrimSpace(cfg.Name)
	cfg.TrustedProxy = strings.TrimSpace(cfg.TrustedProxy)
	current := a.Config()
	cfg.WebDAVEnabled, cfg.WebDAVPath, cfg.WebDAVUser, cfg.WebDAVListen = current.WebDAVEnabled, current.WebDAVPath, current.WebDAVUser, current.WebDAVListen
	if !cfg.valid() {
		httpx.Error(w, 400, "请检查面板名称、监听 IP、端口、会话和登录防护参数")
		return
	}
	data, _ := json.Marshal(cfg)
	a.mu.Lock()
	defer a.mu.Unlock()
	previous := a.config
	cookie, _ := r.Cookie(cookieName)
	var renewing *session
	var expiry int64
	if previous.Hours != cfg.Hours && cookie != nil {
		now := time.Now()
		if s := a.sessions[sessionID(cookie.Value)]; s != nil && s.ctx.Err() == nil && !s.expired(now) {
			renewing = s
			expiry = sessionExpiry(now, cfg.Hours)
		}
	}
	if err := a.saveConfig(r.Context(), data, cfg.LoginAttempts == 0, renewing, expiry); err != nil {
		httpx.Error(w, 500, "无法保存设置")
		return
	}
	a.config = cfg
	if previous.LoginAttempts != cfg.LoginAttempts || previous.LoginWindowMinutes != cfg.LoginWindowMinutes || previous.TrustedProxy != cfg.TrustedProxy {
		for ip, f := range a.failures {
			if cfg.LoginAttempts == 0 || f.until.IsZero() {
				delete(a.failures, ip)
			}
		}
	}
	if renewing != nil {
		// Keep the session context so connected terminals can continue using it.
		renewing.expires = expiry
		a.scheduleExpiry(renewing)
		setSessionCookie(w, r, cookie.Value, expiry)
	}
	if !cfg.Terminal {
		a.closeTerminals()
	}
	httpx.JSON(w, cfg)
}

func (a *App) password(w http.ResponseWriter, r *http.Request) {
	var in struct{ Current, Password string }
	if !httpx.Decode(w, r, &in) {
		return
	}
	if in.Password == "" {
		httpx.Error(w, 400, "请输入新密码")
		return
	}
	previous := a.verify(w, r, in.Current)
	if previous == nil {
		return
	}
	hash, err := passwordHash(in.Password)
	if err != nil {
		httpx.Error(w, 500, "无法生成密码摘要")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !bytes.Equal(previous, a.hash) {
		httpx.Error(w, 401, "密码已变更，请重试")
		return
	}
	if _, err = a.db.ExecContext(r.Context(), "UPDATE panel SET hash=? WHERE id=1", hash); err != nil {
		httpx.Error(w, 500, "无法保存密码")
		return
	}
	a.hash = hash
	for _, s := range a.sessions {
		a.dropSession(s)
	}
	expireCookie(w)
	_ = os.Remove(a.initial)
	httpx.JSON(w, map[string]bool{"ok": true})
}
