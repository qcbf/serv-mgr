package panel

import (
	"context"
	"errors"
	"net/http"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"serv-mgr/internal/httpx"
)

const tmuxPrefix = "sm_"

var (
	tmuxName      = regexp.MustCompile("^[A-Za-z0-9_-]{1,32}$")
	tmuxSessionID = regexp.MustCompile("^[1-9][0-9]{0,9}/\\$[0-9]{1,10}$")
	tmuxWindowID  = regexp.MustCompile("^@[0-9]{1,10}$")
	tmuxPaneID    = regexp.MustCompile("^%[0-9]{1,10}$")
)

type tmuxSession struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Attached int          `json:"attached"`
	Mouse    bool         `json:"mouse"`
	Windows  []tmuxWindow `json:"windows"`
}

type tmuxWindow struct {
	ID     string     `json:"id"`
	Index  int        `json:"index"`
	Name   string     `json:"name"`
	Active bool       `json:"active"`
	Zoomed bool       `json:"zoomed"`
	Sync   bool       `json:"sync"`
	Width  int        `json:"width"`
	Height int        `json:"height"`
	Panes  []tmuxPane `json:"panes"`
}

type tmuxPane struct {
	ID      string `json:"id"`
	Index   int    `json:"index"`
	Active  bool   `json:"active"`
	Left    int    `json:"left"`
	Top     int    `json:"top"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Command string `json:"command"`
	Path    string `json:"path"`
	Dead    bool   `json:"dead"`
}

type tmuxCLI string

func (tmux tmuxCLI) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := terminalCommand(ctx, string(tmux), append([]string{"-L", "servmgr"}, args...)...)
	cmd.Env = slices.DeleteFunc(cmd.Env, func(env string) bool {
		return strings.HasPrefix(env, "TMUX=") || strings.HasPrefix(env, "TMUX_PANE=")
	})
	return cmd
}

func (tmux tmuxCLI) run(ctx context.Context, args ...string) (string, error) {
	cmd := tmux.command(ctx, args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return string(out), err
}

func tmuxError(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return strings.TrimSpace(string(exit.Stderr))
	}
	return ""
}

// Read the whole hierarchy in one server command. Replace record separators
// inside text fields, including names set by clients outside the panel.
const tmuxIdentity = "#{pid}/#{session_id}"
const tmuxSnapshot = tmuxIdentity + "\t#{s|[\t\r\n]| |:session_name}\t#{session_attached}\t#{mouse}" +
	"\t#{window_id}\t#{window_index}\t#{s|[\t\r\n]| |:window_name}\t#{window_active}\t#{window_zoomed_flag}" +
	"\t#{synchronize-panes}\t#{window_width}\t#{window_height}\t#{pane_id}\t#{pane_index}\t#{pane_active}" +
	"\t#{pane_left}\t#{pane_top}\t#{pane_width}\t#{pane_height}\t#{s|[\t\r\n]| |:pane_current_command}" +
	"\t#{s|[\t\r\n]| |:pane_current_path}\t#{pane_dead}"

func (tmux tmuxCLI) sessions(ctx context.Context) ([]tmuxSession, error) {
	out, err := tmux.run(ctx, "list-panes", "-a", "-F", tmuxSnapshot)
	if err != nil {
		message := tmuxError(err)
		if strings.HasPrefix(message, "no server running on ") ||
			(strings.HasPrefix(message, "error connecting to ") && strings.HasSuffix(message, "(No such file or directory)")) {
			return []tmuxSession{}, nil
		}
		return nil, err
	}
	return parseTmuxSnapshot(out)
}

func parseTmuxSnapshot(out string) ([]tmuxSession, error) {
	number := func(s string) int { n, _ := strconv.Atoi(s); return n }
	on := func(s string) bool { return s == "1" || s == "on" }
	sessions := []tmuxSession{}
	var session *tmuxSession
	var window *tmuxWindow
	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 22 || !tmuxSessionID.MatchString(f[0]) || !tmuxWindowID.MatchString(f[4]) || !tmuxPaneID.MatchString(f[12]) {
			return nil, errors.New("无法读取 tmux 窗格列表")
		}
		name, managed := strings.CutPrefix(f[1], tmuxPrefix)
		if !managed {
			continue
		}
		if session == nil || session.ID != f[0] {
			sessions = append(sessions, tmuxSession{ID: f[0], Name: name, Attached: number(f[2]), Mouse: on(f[3])})
			session = &sessions[len(sessions)-1]
			window = nil
		}
		if window == nil || window.ID != f[4] {
			session.Windows = append(session.Windows, tmuxWindow{
				ID: f[4], Index: number(f[5]), Name: f[6], Active: on(f[7]), Zoomed: on(f[8]),
				Sync: on(f[9]), Width: number(f[10]), Height: number(f[11]),
			})
			window = &session.Windows[len(session.Windows)-1]
		}
		window.Panes = append(window.Panes, tmuxPane{
			ID: f[12], Index: number(f[13]), Active: on(f[14]), Left: number(f[15]), Top: number(f[16]),
			Width: number(f[17]), Height: number(f[18]), Command: f[19], Path: f[20], Dead: on(f[21]),
		})
	}
	return sessions, nil
}

type tmuxRequest struct {
	Action  string `json:"action"`
	Session string `json:"session"`
	Window  string `json:"window"`
	Pane    string `json:"pane"`
	Name    string `json:"name"`
	Value   string `json:"value"`
}

func tmuxTarget(id string) string {
	// Include the server PID in browser IDs because tmux starts its IDs at zero again after exit.
	_, target, _ := strings.Cut(id, "/")
	return target
}

func (in tmuxRequest) exists(sessions []tmuxSession) bool {
	for _, session := range sessions {
		if session.ID != in.Session {
			continue
		}
		if in.Window == "" {
			return true
		}
		for _, window := range session.Windows {
			if window.ID == in.Window {
				return in.Pane == "" || slices.ContainsFunc(window.Panes, func(p tmuxPane) bool { return p.ID == in.Pane })
			}
		}
	}
	return false
}

func (in tmuxRequest) args() ([]string, string) {
	const invalid = "不支持的 tmux 操作或参数"
	if in.Action == "new-session" {
		if !tmuxName.MatchString(in.Name) {
			return nil, "会话名须为 1–32 个英文字母、数字、下划线或连字符"
		}
		return []string{"new-session", "-d", "-P", "-F", tmuxIdentity, "-s", tmuxPrefix + in.Name}, ""
	}
	if !tmuxSessionID.MatchString(in.Session) || (in.Window != "" && !tmuxWindowID.MatchString(in.Window)) ||
		(in.Pane != "" && (in.Window == "" || !tmuxPaneID.MatchString(in.Pane))) {
		return nil, "tmux 目标无效"
	}
	session := tmuxTarget(in.Session)
	switch {
	case in.Pane != "":
		target := session + ":" + in.Window + "." + in.Pane
		switch in.Action {
		case "select-pane", "kill-pane", "clear-history":
			return []string{in.Action, "-t", target}, ""
		case "split-window":
			if in.Value == "horizontal" || in.Value == "vertical" {
				return []string{"split-window", "-" + in.Value[:1], "-c", "#{pane_current_path}", "-t", target}, ""
			}
		case "zoom-pane":
			return []string{"resize-pane", "-Z", "-t", target}, ""
		case "resize-pane":
			if len(in.Value) == 1 && strings.Contains("LRUD", in.Value) {
				return []string{"resize-pane", "-" + in.Value, "-t", target, "5"}, ""
			}
		case "swap-pane":
			if in.Value == "U" || in.Value == "D" {
				return []string{"swap-pane", "-" + in.Value, "-t", target}, ""
			}
		case "capture-pane":
			return []string{"capture-pane", "-p", "-J", "-S", "-500", "-t", target}, ""
		}
	case in.Window != "":
		target := session + ":" + in.Window
		switch in.Action {
		case "select-window":
			return []string{"select-window", "-t", target}, ""
		case "kill-window":
			return []string{"unlink-window", "-k", "-t", target}, ""
		case "rename-window":
			if name, ok := tmuxWindowName(in.Name); ok {
				return []string{"rename-window", "-t", target, "--", name}, ""
			}
			return nil, "窗口名须为 1–64 个字符，且不能含控制字符"
		case "select-layout":
			switch in.Value {
			case "even-horizontal", "even-vertical", "main-horizontal", "main-vertical", "tiled":
				return []string{"select-layout", "-t", target, in.Value}, ""
			}
		case "synchronize-panes":
			if in.Value == "on" || in.Value == "off" {
				return []string{"set-option", "-w", "-t", target, "synchronize-panes", in.Value}, ""
			}
		}
	default:
		switch in.Action {
		case "rename-session":
			if !tmuxName.MatchString(in.Name) {
				return nil, "会话名须为 1–32 个英文字母、数字、下划线或连字符"
			}
			return []string{"rename-session", "-t", session, tmuxPrefix + in.Name}, ""
		case "kill-session":
			return []string{"kill-session", "-t", session}, ""
		case "new-window":
			args := []string{"new-window", "-t", session + ":", "-c", "#{pane_current_path}"}
			if in.Name == "" {
				return args, ""
			}
			if name, ok := tmuxWindowName(in.Name); ok {
				return append(args, "-n", name), ""
			}
			return nil, "窗口名须为 1–64 个字符，且不能含控制字符"
		case "mouse":
			if in.Value == "on" || in.Value == "off" {
				return []string{"set-option", "-t", session, "mouse", in.Value}, ""
			}
		}
	}
	return nil, invalid
}

func tmuxWindowName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.ContainsFunc(name, unicode.IsControl) {
		return "", false
	}
	// tmux expands formats in window names even when invoked with an argument vector.
	name = strings.ReplaceAll(name, "#", "##")
	if base, endsWithSeparator := strings.CutSuffix(name, ";"); endsWithSeparator {
		name = base + "\\;"
	}
	return name, true
}

func (a *App) manageTmux(w http.ResponseWriter, r *http.Request, s *session) {
	if runtime.GOOS != "linux" {
		httpx.Error(w, 501, "tmux 需要 Linux")
		return
	}
	if !a.Config().Terminal || s.ctx.Err() != nil {
		httpx.Error(w, 403, "Web 终端不可用")
		return
	}
	program, err := exec.LookPath("tmux")
	if err != nil {
		if r.Method == http.MethodGet {
			httpx.JSON(w, map[string]any{"installed": false, "sessions": []tmuxSession{}})
		} else {
			httpx.Error(w, 503, "请先在主机上安装 tmux")
		}
		return
	}
	tmux := tmuxCLI(program)
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	if r.Method == http.MethodGet {
		sessions, err := tmux.sessions(ctx)
		if err != nil {
			writeTmuxError(w, err)
			return
		}
		httpx.JSON(w, map[string]any{"installed": true, "sessions": sessions})
		return
	}
	var in tmuxRequest
	if !httpx.Decode(w, r, &in) {
		return
	}
	args, message := in.args()
	if message != "" {
		httpx.Error(w, 400, message)
		return
	}
	if in.Action != "new-session" {
		sessions, err := tmux.sessions(ctx)
		if err != nil {
			writeTmuxError(w, err)
			return
		}
		if !in.exists(sessions) {
			httpx.Error(w, 409, "tmux 会话、窗口或窗格已关闭，请刷新列表")
			return
		}
	}
	out, err := tmux.run(ctx, args...)
	if err != nil {
		writeTmuxError(w, err)
		return
	}
	switch in.Action {
	case "new-session":
		httpx.JSON(w, map[string]string{"id": strings.TrimSpace(out)})
	case "capture-pane":
		const limit = 256 << 10
		truncated := len(out) > limit
		if truncated {
			out = out[len(out)-limit:]
			for len(out) > 0 && !utf8.RuneStart(out[0]) {
				out = out[1:]
			}
		}
		httpx.JSON(w, map[string]any{"text": out, "truncated": truncated})
	default:
		httpx.JSON(w, map[string]bool{"ok": true})
	}
}

func writeTmuxError(w http.ResponseWriter, err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		httpx.Error(w, 504, "等待 tmux 响应超时")
	} else if message := tmuxError(err); strings.HasPrefix(message, "duplicate session: ") {
		httpx.Error(w, 409, "会话名已存在")
	} else if message != "" {
		httpx.Error(w, 409, "tmux 操作失败（"+strings.SplitN(message, "\n", 2)[0]+"）")
	} else {
		httpx.Error(w, 500, "无法读取或操作 tmux")
	}
}
