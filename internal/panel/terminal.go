package panel

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"time"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
	"serv-mgr/internal/httpx"
)

type terminal struct{ cancel context.CancelFunc }

func (a *App) closeTerminals() {
	for t := range a.terminals {
		t.cancel()
	}
}

var tmuxID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

func dimension(n, fallback int) uint16 {
	if n < 2 || n > 800 {
		return uint16(fallback)
	}
	return uint16(n)
}

// The CSRF secret is carried as a subprotocol, never in URLs or access logs.
func (a *App) connect(w http.ResponseWriter, r *http.Request, s *session) {
	if !sameOrigin(r) || !slices.Contains(websocket.Subprotocols(r), "csrf."+s.csrf) || !slices.Contains(websocket.Subprotocols(r), "servmgr") {
		httpx.Error(w, 403, "连接校验失败")
		return
	}
	if runtime.GOOS != "linux" {
		httpx.Error(w, 501, "终端需要 Linux")
		return
	}
	a.mu.Lock()
	cfg := a.config
	if !cfg.Terminal || s.ctx.Err() != nil || (cfg.TerminalLimit > 0 && len(a.terminals) >= cfg.TerminalLimit) {
		a.mu.Unlock()
		httpx.Error(w, 403, "终端不可用或已达到连接上限")
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	t := &terminal{cancel}
	a.terminals[t] = struct{}{}
	a.mu.Unlock()
	defer func() { cancel(); a.mu.Lock(); delete(a.terminals, t); a.mu.Unlock() }()

	u := websocket.Upgrader{Subprotocols: []string{"servmgr"}, CheckOrigin: sameOrigin, HandshakeTimeout: 8 * time.Second}
	ws, err := u.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(64 << 10)
	fail := func(msg string) {
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1011, msg), time.Now().Add(time.Second))
	}
	shell := "/bin/bash"
	if _, err := os.Stat(shell); err != nil {
		shell = "/bin/sh"
	}
	cmd := exec.CommandContext(ctx, shell, "-l")
	q := r.URL.Query()
	if id := q.Get("tmux"); id != "" {
		if !tmuxID.MatchString(id) {
			fail("会话名称不正确")
			return
		}
		if _, err := exec.LookPath("tmux"); err != nil {
			fail("请先安装 tmux")
			return
		}
		cmd = exec.CommandContext(ctx, "tmux", "-L", "servmgr", "new-session", "-A", "-s", "sm_"+id)
	}
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	// Minimal systemd services often have no locale. Use a UTF-8 character
	// set for readline and tmux while preserving configured user locales.
	if lang := os.Getenv("LANG"); (lang == "" || lang == "C" || lang == "POSIX") && os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" {
		cmd.Env = append(cmd.Env, "LC_CTYPE=C.UTF-8")
	}
	if dir, err := os.UserHomeDir(); err == nil {
		if _, err := os.Stat(dir); err == nil {
			cmd.Dir = dir
		}
	}
	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: dimension(cols, 100), Rows: dimension(rows, 32)})
	if err != nil {
		fail("无法启动交互式 Shell")
		return
	}
	defer func() { cancel(); _ = f.Close(); _ = cmd.Wait() }()

	// Backpressure goes to the PTY instead of an unlimited queue of frames.
	go func() {
		defer cancel()
		buf := make([]byte, 8192)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				_ = ws.SetWriteDeadline(time.Now().Add(15 * time.Second))
				if ws.WriteMessage(websocket.BinaryMessage, buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	idleTime := timerDuration(cfg.IdleMinutes, time.Minute)
	var idle *time.Timer
	if idleTime > 0 {
		idle = time.AfterFunc(idleTime, cancel)
		defer idle.Stop()
	}
	go func() {
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		defer ws.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
					return
				}
			}
		}
	}()
	pong := func(string) error { return ws.SetReadDeadline(time.Now().Add(65 * time.Second)) }
	_ = pong("")
	ws.SetPongHandler(pong)
	for {
		kind, p, err := ws.ReadMessage()
		if err != nil {
			return
		}
		if kind == websocket.BinaryMessage {
			if idle != nil {
				idle.Reset(idleTime)
			}
			if _, err = f.Write(p); err != nil {
				return
			}
		} else {
			var size struct{ Cols, Rows int }
			if json.Unmarshal(p, &size) == nil {
				_ = pty.Setsize(f, &pty.Winsize{Cols: dimension(size.Cols, 100), Rows: dimension(size.Rows, 32)})
			}
		}
	}
}
