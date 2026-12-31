// Package daemon manages the running ServMgr instance and its system unit.
// It does not poll systemd or keep a second supervisor process running.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"serv-mgr/internal/hostcmd"
	"serv-mgr/internal/httpx"
)

const (
	unit       = "serv-mgr.service"
	unitPath   = "/etc/systemd/system/" + unit
	properties = "Id,LoadState,ActiveState,UnitFileState,FragmentPath,DropInPaths,MainPID,NeedDaemonReload,Restart"
)

type Manager struct {
	mu               sync.Mutex
	path, exe, dir   string
	expected, issue  string
	systemctl        func(context.Context, ...string) (string, error)
	privileged       bool
	handoff, updated chan struct{}
}

type status struct {
	Available  bool   `json:"available"`
	Installed  bool   `json:"installed"`
	Enabled    bool   `json:"enabled"`
	Active     bool   `json:"active"`
	Current    bool   `json:"current"`
	Legacy     bool   `json:"legacy"`
	PID        int    `json:"pid"`
	MainPID    int    `json:"mainPID"`
	State      string `json:"state"`
	Path       string `json:"path"`
	Executable string `json:"executable"`
	DataDir    string `json:"dataDir"`
	Preview    string `json:"preview,omitempty"`
	Issue      string `json:"issue,omitempty"`
}

func New(template, dir, bind string, port int) *Manager {
	m := &Manager{path: unitPath, dir: dir, privileged: os.Geteuid() == 0, handoff: make(chan struct{}), updated: make(chan struct{})}
	m.exe, _ = os.Executable()
	if runtime.GOOS != "linux" {
		m.issue = "面板守护仅支持使用 systemd 的 Linux 主机。"
		return m
	}
	if st, err := os.Stat("/run/systemd/system"); err != nil || !st.IsDir() {
		m.issue = "未检测到正在运行的 systemd。请使用主机现有的服务管理器运行 ServMgr。"
		return m
	}
	for _, p := range []string{"/usr/bin/systemctl", "/bin/systemctl"} {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0111 != 0 {
			m.systemctl = func(ctx context.Context, args ...string) (string, error) {
				return hostcmd.Run(ctx, 15*time.Second, p, append([]string{"--no-pager", "--no-ask-password"}, args...)...)
			}
			break
		}
	}
	if m.systemctl == nil {
		m.issue = "找不到 systemctl，无法管理系统服务。"
		return m
	}
	expected, err := renderUnit(template, m.exe, dir, bind, port)
	if err != nil {
		m.issue = err.Error()
	} else {
		m.expected = expected
	}
	return m
}

// Use the shipped service as the single source of the restart policy.
// Arguments are taken from startup, never from the HTTP action.
func renderUnit(template, exe, dir, bind string, port int) (string, error) {
	for _, p := range []string{exe, dir} {
		if !strings.HasPrefix(p, "/") || strings.TrimSpace(p) != p || strings.ContainsAny(p, `%"'\$`) || strings.IndexFunc(p, unicode.IsControl) >= 0 {
			return "", errors.New("请使用固定的绝对路径，避免引号、反斜杠、控制字符、% 和 $")
		}
	}
	quote := func(v string) string {
		if strings.Contains(v, " ") {
			return `"` + v + `"`
		}
		return v
	}
	cmd := quote(exe) + " -data-dir " + quote(dir)
	if bind != "" {
		if net.ParseIP(bind) == nil {
			return "", errors.New("监听地址无效")
		}
		cmd += " -bind " + bind
	}
	if port != 0 {
		if port < 1 || port > 65535 {
			return "", errors.New("监听端口无效")
		}
		cmd += " -port " + strconv.Itoa(port)
	}
	s := normalize(template)
	if dir != "/var/lib/serv-mgr" {
		s = strings.Replace(s, "StateDirectory=serv-mgr\nStateDirectoryMode=0700\n", "", 1)
	}
	s = strings.Replace(s, "WorkingDirectory=/var/lib/serv-mgr", "WorkingDirectory="+dir, 1)
	s = strings.Replace(s, "ExecStart=/usr/local/sbin/serv-mgr -data-dir /var/lib/serv-mgr", "ExecStart="+cmd, 1)
	if !strings.Contains(s, "\nExecStart="+cmd+"\n") || !strings.Contains(s, "\nWorkingDirectory="+dir+"\n") {
		return "", errors.New("内置服务模板无效")
	}
	return s, nil
}
func normalize(s string) string {
	return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n") + "\n"
}

func (m *Manager) inspect(ctx context.Context) status {
	s := status{PID: os.Getpid(), Path: m.path, Executable: m.exe, DataDir: m.dir, Issue: m.issue, Preview: m.expected}
	if m.systemctl == nil {
		return s
	}
	raw, err := m.systemctl(ctx, "show", "--property="+properties, unit)
	fields := make(map[string]string)
	for line := range strings.Lines(raw) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			fields[k] = v
		}
	}
	load := fields["LoadState"]
	if (err != nil && load != "not-found") || load == "" || fields["ActiveState"] == "" {
		s.Issue = "无法读取 systemd 服务状态，请检查系统总线与权限。"
		return s
	}
	s.Available = true
	s.State = fields["ActiveState"]
	s.Active = s.State == "active"
	s.Enabled = fields["UnitFileState"] == "enabled"
	s.MainPID, _ = strconv.Atoi(fields["MainPID"])
	s.Current = s.MainPID == s.PID && s.Active
	st, err := os.Lstat(m.path)
	s.Installed = err == nil || load != "not-found"
	switch {
	case s.Issue != "":
	case !m.privileged:
		s.Issue = "当前进程没有 root 权限，仅可查看。"
	case fields["Id"] != unit || fields["DropInPaths"] != "" || (fields["FragmentPath"] != "" && fields["FragmentPath"] != m.path):
		s.Issue = "检测到同名外部服务或附加配置，已设为只读。"
	case s.Active && !s.Current:
		s.Issue = "同名服务正在管理另一个进程，已设为只读。"
	case s.State != "active" && s.State != "inactive" && s.State != "failed":
		s.Issue = "服务正在切换状态，请稍后刷新。"
	case fields["NeedDaemonReload"] == "yes" || (load != "not-found" && load != "loaded"):
		s.Issue = "服务被屏蔽、配置异常或尚未重载，请检查 systemctl status serv-mgr.service。"
	case err != nil && !errors.Is(err, os.ErrNotExist):
		s.Issue = "无法检查服务文件。"
	case s.Installed:
		if m.matchesText(m.legacyUnit()) {
			s.Legacy = true
			s.Preview = m.legacyUnit()
		}
		if st == nil || !st.Mode().IsRegular() || st.Size() > 64<<10 || load != "loaded" || fields["FragmentPath"] != m.path || fields["Restart"] != "on-failure" || !m.matches() {
			s.Issue = "同名服务文件已自定义或与当前实例不匹配，面板不会覆盖或删除它。"
		} else if state := fields["UnitFileState"]; state != "enabled" && state != "disabled" {
			s.Issue = "此服务使用了特殊的启用方式，请通过 systemctl 管理。"
		}
	}
	return s
}
func (m *Manager) matches() bool {
	return m.matchesText(m.expected) || m.matchesText(m.legacyUnit())
}

func (m *Manager) legacyUnit() string {
	return strings.Replace(m.expected, "\nRestartSec=2\n", "\nRestartSec=5\n", 1)
}

func (m *Manager) matchesText(expected string) bool {
	st, err := os.Lstat(m.path)
	if expected == "" || err != nil || !st.Mode().IsRegular() || st.Size() > 64<<10 {
		return false
	}
	data, err := os.ReadFile(m.path)
	return err == nil && normalize(string(data)) == expected
}

func (m *Manager) Register(mux *http.ServeMux, version string) {
	m.registerUpdate(mux, version)
	mux.HandleFunc("GET /api/daemon", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		s := m.inspect(r.Context())
		m.mu.Unlock()
		httpx.JSON(w, s)
	})
	mux.HandleFunc("POST /api/daemon", m.change)
}

func (m *Manager) change(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action  string `json:"action"`
		Confirm bool   `json:"confirm"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if !in.Confirm {
		httpx.Error(w, 400, "请确认面板守护操作")
		return
	}
	if !m.beginChange(w) {
		return
	}
	defer m.mu.Unlock()
	s := m.inspect(r.Context())
	if !s.Available || s.Issue != "" {
		httpx.Error(w, 409, s.Issue)
		return
	}
	// Complete changes and rollback even if the browser is closed.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var err error
	switch {
	case in.Action == "install" && !s.Installed:
		if err = m.checkPaths(); err == nil {
			err = m.install(ctx)
		}
	case in.Action == "remove" && s.Installed:
		err = m.remove(ctx, s.Enabled)
	case in.Action == "upgrade" && s.Installed && s.Legacy:
		err = m.upgrade(ctx)
	case in.Action == "enable" && s.Installed && !s.Enabled:
		err = m.command(ctx, "enable")
	case in.Action == "disable" && s.Installed && s.Enabled:
		err = m.command(ctx, "disable")
	case in.Action == "takeover" && s.Installed && !s.Active:
		if err = m.checkPaths(); err == nil {
			w.Header().Set("Connection", "close")
			httpx.JSON(w, map[string]bool{"switching": true})
			_ = http.NewResponseController(w).Flush()
			close(m.handoff)
			return
		}
	default:
		httpx.Error(w, 409, "操作无效或服务状态已变化，请刷新")
		return
	}
	if err != nil {
		httpx.Error(w, 500, err.Error())
		return
	}
	httpx.JSON(w, m.inspect(ctx))
}

// Serialize binary replacement with unit changes, including the interval
// between a successful HTTP response and the listener shutting down.
func (m *Manager) beginChange(w http.ResponseWriter) bool {
	if !m.mu.TryLock() {
		httpx.Error(w, 409, "另一个面板操作尚未完成")
		return false
	}
	select {
	case <-m.handoff:
		httpx.Error(w, 409, "面板正在切换到 systemd")
	case <-m.updated:
		httpx.Error(w, 409, "面板正在重启")
	default:
		return true
	}
	m.mu.Unlock()
	return false
}

func (m *Manager) Handoff() <-chan struct{} { return m.handoff }
func (m *Manager) Updated() <-chan struct{} { return m.updated }

// Start is called only when the manual instance has released its listener
// and flushed the monitor database. Never start a second writer on that DB.
func (m *Manager) Start() error {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	s := m.inspect(ctx)
	if s.Issue != "" || !s.Installed || s.Active {
		return errors.New("启动前服务状态已变化，取消接管")
	}
	return m.command(ctx, "start")
}

func (m *Manager) command(ctx context.Context, action string) error {
	args := []string{action}
	if action != "daemon-reload" {
		args = append(args, unit)
	}
	out, err := m.systemctl(ctx, args...)
	if err != nil {
		msg := strings.TrimSpace(out)
		if len(msg) > 600 {
			msg = msg[:600]
		}
		return fmt.Errorf("systemctl %s 失败 (%w) %s", action, err, msg)
	}
	return nil
}
