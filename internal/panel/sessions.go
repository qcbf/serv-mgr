package panel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"time"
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

// The browser holds the random bearer token. The database uses its digest as the key.
func sessionID(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (a *App) initSessions() error {
	// Keep password changes and session revocation in the same database operation,
	// including a command-line reset or a password change after rolling back.
	_, err := a.db.Exec(`CREATE TABLE IF NOT EXISTS panel_sessions (
 id TEXT PRIMARY KEY NOT NULL, csrf TEXT NOT NULL, created INTEGER NOT NULL, expires INTEGER NOT NULL
 );
 CREATE TRIGGER IF NOT EXISTS panel_revoke_sessions AFTER UPDATE OF hash ON panel BEGIN
   DELETE FROM panel_sessions;
 END;`)
	return err
}

const deleteExpiredSessions = "DELETE FROM panel_sessions WHERE expires<>0 AND expires<=?"

func (a *App) loadSessions() error {
	if _, err := a.db.Exec(deleteExpiredSessions, time.Now().Unix()); err != nil {
		return err
	}
	rows, err := a.db.Query("SELECT id,csrf,created,expires FROM panel_sessions")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		s := new(session)
		var created int64
		if err := rows.Scan(&s.id, &s.csrf, &created, &s.expires); err != nil {
			return err
		}
		s.created = time.Unix(0, created)
		a.sessions[s.id] = s
	}
	if err := rows.Err(); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, s := range a.sessions {
		a.activateSession(s)
	}
	return nil
}

// Caller holds a.mu. Update the live sessions after the database commits.
func (a *App) createSession(ctx context.Context, token string, previous *session) (*session, error) {
	now := time.Now()
	var removed []*session
	for _, s := range a.sessions {
		if s.expired(now) {
			a.dropSession(s)
		}
	}
	if previous != nil && a.sessions[previous.id] == previous {
		removed = append(removed, previous)
	}
	if limit := a.config.SessionLimit; limit > 0 && len(a.sessions)-len(removed) >= limit {
		active := make([]*session, 0, len(a.sessions)-len(removed))
		for _, s := range a.sessions {
			if s != previous {
				active = append(active, s)
			}
		}
		slices.SortFunc(active, func(a, b *session) int { return a.created.Compare(b.created) })
		removed = append(removed, active[:len(active)-limit+1]...)
	}
	s := &session{id: sessionID(token), csrf: secret(), created: now, expires: sessionExpiry(now, a.config.Hours)}
	if err := a.saveSession(ctx, s, removed); err != nil {
		return nil, err
	}
	for _, old := range removed {
		a.dropSession(old)
	}
	a.activateSession(s)
	return s, nil
}

func (a *App) saveSession(ctx context.Context, s *session, removed []*session) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(deleteExpiredSessions, s.created.Unix()); err != nil {
		return err
	}
	for _, old := range removed {
		if _, err := tx.Exec("DELETE FROM panel_sessions WHERE id=?", old.id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("INSERT INTO panel_sessions(id,csrf,created,expires) VALUES(?,?,?,?)", s.id, s.csrf, s.created.UnixNano(), s.expires); err != nil {
		return err
	}
	return tx.Commit()
}

// These methods run with a.mu held. The context and timer belong to the process.
func (a *App) activateSession(s *session) {
	s.ctx, s.cancel = context.WithCancel(a.ctx)
	a.sessions[s.id] = s
	a.scheduleExpiry(s)
}

func (a *App) dropSession(s *session) {
	delete(a.sessions, s.id)
	if s.timer != nil {
		s.timer.Stop()
	}
	s.cancel()
}

func sessionExpiry(now time.Time, hours int) int64 {
	if hours == 0 {
		return 0
	}
	return now.Add(timerDuration(hours, time.Hour)).Unix()
}

func (s *session) expired(now time.Time) bool {
	return s.expires != 0 && s.expires <= now.Unix()
}

func (a *App) scheduleExpiry(s *session) {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.expires == 0 {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(time.Until(time.Unix(s.expires, 0)), func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if s.timer == timer && a.sessions[s.id] == s {
			a.dropSession(s)
		}
	})
	s.timer = timer
}

func (a *App) find(r *http.Request) *session {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[sessionID(c.Value)]
	if s == nil || s.ctx.Err() != nil || s.expired(time.Now()) {
		return nil
	}
	return s
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expiry int64) {
	expires := time.Unix(expiry, 0)
	if expiry == 0 {
		expires = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true,
		Secure: r.TLS != nil || strings.HasPrefix(r.Header.Get("Origin"), "https://"), SameSite: http.SameSiteStrictMode, Expires: expires})
}

func expireCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", HttpOnly: true, MaxAge: -1, SameSite: http.SameSiteStrictMode})
}
