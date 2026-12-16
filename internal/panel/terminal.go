package panel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
	"serv-mgr/internal/httpx"
)

type terminal struct {
	cancel  context.CancelFunc
	ctx     context.Context
	session *session
	pid     int
	tmux    tmuxCLI
}

func (a *App) closeTerminals() {
	for _, t := range a.terminals {
		t.cancel()
	}
}

func dimension(n, fallback int) uint16 {
	if n < 2 || n > 800 {
		return uint16(fallback)
	}
	return uint16(n)
}

func terminalCommand(ctx context.Context, program string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, program, args...)
	// This PTY is remote even when the host has a desktop clipboard and no SSH markers.
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor", "PI_CLIPBOARD_OSC52=1")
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
	return cmd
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
	id := secret()
	t := &terminal{cancel: cancel, ctx: ctx, session: s}
	a.terminals[id] = t
	a.mu.Unlock()
	defer func() { cancel(); a.mu.Lock(); delete(a.terminals, id); a.mu.Unlock() }()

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
	q := r.URL.Query()
	var cmd *exec.Cmd
	var tmux tmuxCLI
	if id, name := q.Get("tmuxSession"), q.Get("tmux"); id != "" || name != "" {
		if (id != "" && !tmuxSessionID.MatchString(id)) || (id == "" && !tmuxName.MatchString(name)) {
			fail("tmux 会话标识不正确")
			return
		}
		program, err := exec.LookPath("tmux")
		if err != nil {
			fail("请先安装 tmux")
			return
		}
		tmux = tmuxCLI(program)
		if id != "" {
			lookup, done := context.WithTimeout(ctx, 5*time.Second)
			sessions, err := tmux.sessions(lookup)
			done()
			if err != nil {
				fail("无法读取 tmux 会话")
				return
			}
			if !(tmuxRequest{Session: id}).exists(sessions) {
				fail("tmux 会话已结束")
				return
			}
			cmd = tmux.command(ctx, "attach-session", "-t", tmuxTarget(id))
		} else {
			cmd = tmux.command(ctx, "new-session", "-A", "-s", tmuxPrefix+name)
		}
	} else {
		shell := "/bin/bash"
		if _, err := os.Stat(shell); err != nil {
			shell = "/bin/sh"
		}
		cmd = terminalCommand(ctx, shell, "-l")
	}
	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: dimension(cols, 100), Rows: dimension(rows, 32)})
	if err != nil {
		fail("无法启动交互式 Shell")
		return
	}
	defer func() { cancel(); _ = f.Close(); _ = cmd.Wait() }()

	if q.Get("cwd") == "1" {
		a.mu.Lock()
		t.pid, t.tmux = cmd.Process.Pid, tmux
		a.mu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if err := ws.WriteJSON(map[string]string{"id": id}); err != nil {
			return
		}
	}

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

func (a *App) terminalDirectory(w http.ResponseWriter, r *http.Request, s *session) {
	a.mu.Lock()
	t := a.terminals[r.URL.Query().Get("id")]
	if t == nil || t.session != s || t.pid == 0 || t.ctx.Err() != nil {
		a.mu.Unlock()
		httpx.Error(w, 409, "终端连接已失效，请重新连接")
		return
	}
	pid, tmux, terminalCtx := t.pid, t.tmux, t.ctx
	a.mu.Unlock()

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	stop := context.AfterFunc(terminalCtx, cancel)
	defer stop()
	dir, err := terminalWorkingDirectory(ctx, pid, tmux)
	if terminalCtx.Err() != nil {
		httpx.Error(w, 409, "终端连接已失效，请重新连接")
		return
	}
	if err != nil || !path.IsAbs(dir) {
		httpx.Error(w, 409, "无法读取当前终端目录，请检查目录后重试")
		return
	}
	httpx.JSON(w, map[string]string{"path": dir})
}

func terminalWorkingDirectory(ctx context.Context, pid int, tmux tmuxCLI) (string, error) {
	proc := "/proc/" + strconv.Itoa(pid)
	if tmux == "" {
		return os.Readlink(proc + "/cwd")
	}

	// Use the attached client's tty so switching windows or sessions inside
	// tmux is reflected even when its management sidebar is closed.
	tty, err := os.Readlink(proc + "/fd/0")
	if err != nil {
		return "", err
	}
	out, err := tmux.run(ctx, "display-message", "-p", "-c", tty, "-F", "#{client_tty}\n#{pane_current_path}")
	if err != nil {
		return "", err
	}
	client, dir, _ := strings.Cut(strings.TrimSuffix(out, "\n"), "\n")
	if client != tty {
		return "", errors.New("tmux client is no longer attached")
	}
	return dir, nil
}
