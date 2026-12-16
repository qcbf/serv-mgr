package panel

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"serv-mgr/internal/httpx"
)

// Only an explicitly configured direct peer may supply a single client IP.
// The proxy must overwrite X-Real-IP, even if the client sent it.
func loginIP(r *http.Request, proxy string) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	trusted, err := netip.ParseAddr(proxy)
	if err == nil && peer.Unmap() == trusted.Unmap() && len(r.Header.Values("X-Real-IP")) == 1 {
		if ip, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil && ip.Zone() == "" {
			return ip.Unmap().String()
		}
	}
	return peer.Unmap().String()
}

func (a *App) loadBans(reset bool) error {
	if _, err := a.db.Exec(`CREATE TABLE IF NOT EXISTS login_bans (
  ip TEXT PRIMARY KEY, attempts INTEGER NOT NULL, expires INTEGER NOT NULL)`); err != nil {
		return err
	}
	if reset || a.config.LoginAttempts == 0 {
		_, err := a.db.Exec("DELETE FROM login_bans")
		return err
	}
	if _, err := a.db.Exec("DELETE FROM login_bans WHERE expires<=?", time.Now().UnixMilli()); err != nil {
		return err
	}
	rows, err := a.db.Query("SELECT ip, attempts, expires FROM login_bans")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var ip string
		var count int
		var expires int64
		if err := rows.Scan(&ip, &count, &expires); err != nil {
			return err
		}
		a.failures[ip] = failure{count: count, until: time.UnixMilli(expires)}
	}
	return rows.Err()
}

func (a *App) saveConfig(ctx context.Context, data []byte, clearBans bool, renewing *session, expiry int64) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE panel SET config=? WHERE id=1", data); err != nil {
		return err
	}
	if clearBans {
		if _, err := tx.Exec("DELETE FROM login_bans"); err != nil {
			return err
		}
	}
	if renewing != nil {
		if _, err := tx.Exec("UPDATE panel_sessions SET expires=? WHERE id=?", expiry, renewing.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Failed attempts are transient. Persist only actual bans and never extend
// their deadlines on subsequent blocked requests. Caller holds a.mu.
func (a *App) recordFailure(ip string, now time.Time) {
	if a.config.LoginAttempts == 0 {
		return
	}
	f := a.failures[ip]
	if f.until.After(now) {
		return
	}
	if f.count == 0 || now.Sub(f.first) >= timerDuration(a.config.LoginWindowMinutes, time.Minute) {
		f = failure{first: now}
	}
	f.count++
	if f.count >= a.config.LoginAttempts {
		f.until = now.Add(timerDuration(a.config.LoginBanMinutes, time.Minute))
		if _, err := a.db.Exec("INSERT OR REPLACE INTO login_bans(ip,attempts,expires) VALUES(?,?,?)", ip, f.count, f.until.UnixMilli()); err != nil {
			log.Printf("登录封禁仅在当前进程有效，保存失败 %v", err)
		}
	}
	a.failures[ip] = f
}

func (a *App) expireFailures(now time.Time) {
	expired := false
	for ip, f := range a.failures {
		if !f.until.IsZero() {
			if f.until.After(now) {
				continue
			}
			expired = true
		} else if now.Sub(f.first) < timerDuration(a.config.LoginWindowMinutes, time.Minute) {
			continue
		}
		delete(a.failures, ip)
	}
	if expired {
		if _, err := a.db.Exec("DELETE FROM login_bans WHERE expires<=?", now.UnixMilli()); err != nil {
			log.Printf("清理过期登录封禁失败 %v", err)
		}
	}
}

func blockedResponse(w http.ResponseWriter, until, now time.Time) {
	seconds := int64((until.Sub(now)-1)/time.Second) + 1
	w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
	httpx.Error(w, 429, fmt.Sprintf("此 IP 登录失败次数过多，已临时封禁，请在 %d 秒后重试", seconds))
}

func (a *App) bans(w http.ResponseWriter, r *http.Request) {
	type row struct {
		IP    string `json:"ip"`
		Count int    `json:"count"`
		Until int64  `json:"until"`
	}
	rows := []row{}
	a.mu.Lock()
	a.expireFailures(time.Now())
	current := loginIP(r, a.config.TrustedProxy)
	for ip, f := range a.failures {
		if !f.until.IsZero() {
			rows = append(rows, row{ip, f.count, f.until.UnixMilli()})
		}
	}
	a.mu.Unlock()
	slices.SortFunc(rows, func(a, b row) int { return strings.Compare(a.IP, b.IP) })
	httpx.JSON(w, map[string]any{"current": current, "items": rows})
}

func (a *App) unban(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IP    string
		Until int64
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	f, ok := a.failures[in.IP]
	if !ok || f.until.IsZero() || f.until.UnixMilli() != in.Until {
		httpx.Error(w, 409, "封禁记录已变化，请刷新列表")
		return
	}
	if _, err := a.db.ExecContext(r.Context(), "DELETE FROM login_bans WHERE ip=?", in.IP); err != nil {
		httpx.Error(w, 500, "无法解除封禁")
		return
	}
	delete(a.failures, in.IP)
	httpx.JSON(w, map[string]bool{"ok": true})
}
