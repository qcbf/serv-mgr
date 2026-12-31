package system

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"serv-mgr/internal/hostcmd"
)

const sshDropin = "/etc/ssh/sshd_config.d/00-serv-mgr.conf"
const sshHeader = "# Managed by serv-mgr\n"

func sshUnit(ctx context.Context) string {
	if state, err := hostcmd.Output(ctx, 3*time.Second, "systemctl", "show", "ssh.service", "-p", "LoadState", "--value"); err == nil && state == "loaded" {
		return "ssh.service"
	}
	return "sshd.service"
}

func active(ctx context.Context, unit string) bool {
	_, err := hostcmd.Output(ctx, 3*time.Second, "systemctl", "is-active", "--quiet", unit)
	return err == nil
}

func sshSocket(ctx context.Context) bool {
	return active(ctx, "ssh.socket") || active(ctx, "sshd.socket")
}

func effectiveSSH(text string) map[string]string {
	result := map[string]string{}
	for line := range strings.SplitSeq(text, "\n") {
		key, value, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		switch key {
		case "port", "listenaddress", "passwordauthentication", "pubkeyauthentication", "permitrootlogin", "maxauthtries", "logingracetime", "clientaliveinterval", "clientalivecountmax", "authorizedkeysfile", "authenticationmethods", "kbdinteractiveauthentication":
			value = strings.TrimSpace(value)
			if key == "permitrootlogin" && value == "without-password" {
				value = "prohibit-password"
			}
			if prev := result[key]; prev != "" {
				value = prev + ", " + value
			}
			result[key] = value
		}
	}
	return result
}

// An empty user returns the global defaults. With a user, sshd also applies
// account-specific Match blocks, evaluated for a local connection.
func readSSH(ctx context.Context, user string) (map[string]string, error) {
	args := []string{"-T"}
	if user != "" {
		args = append(args, "-C", "user="+user+",host=localhost,addr=127.0.0.1")
	}
	out, err := hostcmd.Output(ctx, 6*time.Second, "sshd", args...)
	if err != nil {
		return nil, err
	}
	return effectiveSSH(out), nil
}

func sshInfo(r *http.Request) (data, error) {
	if !installed("sshd") {
		return data{"installed": false, "apt": installed("apt-get")}, nil
	}
	ctx := r.Context()
	unit := sshUnit(ctx)
	d := data{"installed": true, "unit": unit, "active": active(ctx, unit), "socket": sshSocket(ctx),
		"config": map[string]string{}, "keys": []sshKey{}, "users": []string{}}
	cfg, err := readSSH(ctx, "")
	if err != nil {
		d["error"] = err.Error()
		return d, nil
	}
	root, err := readSSH(ctx, "root")
	if err == nil {
		cfg["permitrootlogin"] = root["permitrootlogin"]
	}
	d["config"] = cfg
	if curr, err := loadText(sshDropin); err == nil {
		d["managed"] = strings.HasPrefix(curr, sshHeader)
		d["version"] = digest(curr)
	} else if os.IsNotExist(err) {
		d["managed"] = true
		d["version"] = ""
	}
	if err := sshKeysInfo(ctx, r.URL.Query().Get("user"), root, d); err != nil {
		d["keysError"] = err.Error()
	}
	return d, nil
}

// Only change directives explicitly submitted. In particular, adjusting a
// keepalive or port must preserve custom authentication and MFA settings.
func sshDirectives(c change) (map[string]string, error) {
	fields := map[string]string{}
	if c.Mode != "" {
		switch c.Mode {
		case "key":
			fields["PasswordAuthentication"] = "no"
			fields["PubkeyAuthentication"] = "yes"
			fields["AuthenticationMethods"] = "publickey"
		case "password":
			fields["PasswordAuthentication"] = "yes"
			fields["PubkeyAuthentication"] = "no"
			fields["AuthenticationMethods"] = "password"
		case "both":
			fields["PasswordAuthentication"] = "yes"
			fields["PubkeyAuthentication"] = "yes"
			fields["AuthenticationMethods"] = "publickey password"
		default:
			return nil, errors.New("请选择可用的 SSH 登录方式")
		}
		fields["KbdInteractiveAuthentication"] = "no"
	}
	if c.RootLogin != "" {
		switch c.RootLogin {
		case "yes", "no", "prohibit-password", "forced-commands-only":
			fields["PermitRootLogin"] = c.RootLogin
		default:
			return nil, errors.New("请选择可用的 root 登录方式")
		}
	}
	if c.Port != 0 {
		if c.Port < 1 || c.Port > 65535 {
			return nil, errors.New("SSH 端口应为 1 至 65535")
		}
		fields["Port"] = strconv.Itoa(c.Port)
	}
	for key, n := range map[string]*int{"ClientAliveInterval": c.Interval, "ClientAliveCountMax": c.Count} {
		if n != nil {
			if *n < 0 {
				return nil, errors.New("保活间隔和重试次数不能为负数")
			}
			fields[key] = strconv.Itoa(*n)
		}
	}
	if len(fields) == 0 {
		return nil, errors.New("请选择要修改的 SSH 设置")
	}
	return fields, nil
}

func sshContent(previous string, fields map[string]string) (string, error) {
	if previous != "" && !strings.HasPrefix(previous, sshHeader) {
		return "", errors.New("同名 SSH 配置文件不由面板管理")
	}
	lines := []string{}
	for line := range strings.SplitSeq(strings.TrimPrefix(previous, sshHeader), "\n") {
		key, _, ok := strings.Cut(line, " ")
		if line == "" {
			continue
		}
		switch key {
		case "Port", "ClientAliveInterval", "ClientAliveCountMax", "PermitRootLogin", "PasswordAuthentication", "PubkeyAuthentication", "AuthenticationMethods", "KbdInteractiveAuthentication":
		default:
			return "", errors.New("面板的 SSH 文件中含自定义配置，已保留原文件")
		}
		if !ok {
			return "", errors.New("SSH 配置不完整，请检查 " + sshDropin)
		}
		if fields[key] == "" {
			lines = append(lines, line)
		}
	}
	for key, value := range fields {
		lines = append(lines, key+" "+value)
	}
	slices.Sort(lines)
	return sshHeader + strings.Join(lines, "\n") + "\n", nil
}

func verifySSH(ctx context.Context, fields map[string]string) error {
	if err := run(ctx, "sshd", "-t"); err != nil {
		return err
	}
	cfg, err := readSSH(ctx, "")
	if err != nil {
		return err
	}
	for key, value := range fields {
		if cfg[strings.ToLower(key)] != value {
			return fmt.Errorf("SSH 未采用 %s 设置，请检查 sshd_config 的 Include 顺序及重复配置", key)
		}
	}
	if target := fields["PermitRootLogin"]; target != "" {
		root, err := readSSH(ctx, "root")
		if err != nil {
			return err
		}
		if root["permitrootlogin"] != target {
			return errors.New("root 的登录方式受 Match 规则覆盖，请检查 SSH 配置")
		}
	}
	return nil
}

func changeSSH(ctx context.Context, c change) error {
	if c.Action == "install" && !installed("sshd") {
		return install(ctx, "openssh-server")
	}
	unit := sshUnit(ctx)
	switch c.Action {
	case "start":
		return run(ctx, "systemctl", "start", unit)
	case "validate":
		return run(ctx, "sshd", "-t")
	case "keepalive":
		count, err := strconv.Atoi(c.Value)
		if err != nil {
			return errAction
		}
		interval := c.Size
		c = change{Interval: &interval, Count: &count, Version: c.Version}
	case "reload", "configure":
	default:
		return errAction
	}
	if !active(ctx, unit) {
		return errors.New("请先启动 SSH 服务")
	}
	if err := run(ctx, "sshd", "-t"); err != nil {
		return err
	}
	if c.Action == "reload" {
		return run(ctx, "systemctl", "reload", unit)
	}
	fields, err := sshDirectives(c)
	if err != nil {
		return err
	}
	if c.Port != 0 {
		if sshSocket(ctx) {
			return errors.New("端口由 systemd 套接字管理，请在 SSH 套接字配置中修改")
		}
		current, err := readSSH(ctx, "")
		if err != nil {
			return err
		}
		if current["port"] != fields["Port"] {
			test, err := net.Listen("tcp", ":"+fields["Port"])
			if err != nil {
				return fmt.Errorf("端口 %d 不可用，请确认未被占用", c.Port)
			}
			_ = test.Close()
		}
	}
	old, err := loadText(sshDropin)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if (err == nil && (digest(old) != c.Version || !strings.HasPrefix(old, sshHeader))) || (err != nil && c.Version != "") {
		return errors.New("已有 SSH 配置不由面板管理或已被修改，请刷新")
	}
	next, err := sshContent(old, fields)
	if err != nil {
		return err
	}
	if err = storeText(sshDropin, next, c.Version, 0644); err != nil {
		return err
	}
	err = verifySSH(ctx, fields)
	reloaded := err == nil
	if reloaded {
		err = run(ctx, "systemctl", "reload", unit)
		if err == nil && c.Port != 0 {
			err = waitSSHPort(ctx, fields["Port"])
		}
	}
	if err == nil {
		return nil
	}
	if rollback := restoreSSH(sshDropin, old, next); rollback != nil {
		return fmt.Errorf("%v。还原文件失败，请立即检查 %s（%w）", err, sshDropin, rollback)
	}
	if reloaded {
		recovery, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if restore := run(recovery, "systemctl", "reload-or-restart", unit); restore != nil {
			return fmt.Errorf("%v。配置文件已还原，请检查 SSH 服务状态（%w）", err, restore)
		}
	}
	return fmt.Errorf("SSH 配置已还原。%w", err)
}

func restoreSSH(path, old, next string) error {
	if old != "" {
		return storeText(path, old, digest(next), 0644)
	}
	current, err := loadText(path)
	if err != nil || current != next {
		return errors.New("SSH 文件发生变化")
	}
	return os.Remove(path)
}

// sshd re-execs asynchronously after a reload. Confirm that the kernel sees
// a listener on the new port without opening an SSH session or probing hosts.
func waitSSHPort(ctx context.Context, port string) error {
	value, _ := strconv.Atoi(port)
	suffix := fmt.Sprintf(":%04X", value)
	for range 30 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if tcpListening("/proc/net/tcp", suffix) || tcpListening("/proc/net/tcp6", suffix) {
			return nil
		}
	}
	return fmt.Errorf("未检测到端口 %s 在监听，请检查 ListenAddress 或启动参数", port)
}

func tcpListening(name, suffix string) bool {
	f, err := os.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) > 3 && fields[3] == "0A" && strings.HasSuffix(fields[1], suffix) {
			return true
		}
	}
	return false
}
