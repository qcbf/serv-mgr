package system

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"serv-mgr/internal/hostcmd"
)

var (
	userPattern = regexp.MustCompile("^[a-z_][a-z0-9_-]{0,31}$")
	hostPattern = regexp.MustCompile("^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$")
)

func validDomain(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if !hostPattern.MatchString(label) {
			return false
		}
	}
	return true
}

func loginUsers(passwd string) []string {
	users := []string{}
	for l := range strings.SplitSeq(passwd, "\n") {
		f := strings.Split(l, ":")
		if len(f) != 7 || !userPattern.MatchString(f[0]) || f[6] == "" ||
			strings.HasSuffix(f[6], "/nologin") || strings.HasSuffix(f[6], "/false") {
			continue
		}
		uid, err := strconv.Atoi(f[2])
		if err == nil && (f[0] == "root" || (uid >= 1000 && uid < 65534)) {
			users = append(users, f[0])
		}
	}
	return users
}

func properties(s string) map[string]string {
	p := map[string]string{}
	for l := range strings.SplitSeq(s, "\n") {
		if key, value, ok := strings.Cut(l, "="); ok {
			p[key] = strings.Trim(value, "\"")
		}
	}
	return p
}

func clockProps(ctx context.Context) map[string]string {
	out, _ := hostcmd.Output(ctx, 4*time.Second, "timedatectl", "show", "-p", "Timezone", "-p", "NTP", "-p", "NTPSynchronized", "-p", "CanNTP")
	return properties(out)
}

func timezones(ctx context.Context) []string {
	out, _ := hostcmd.Output(ctx, 5*time.Second, "timedatectl", "list-timezones")
	return strings.Fields(out)
}

func hostInfo(r *http.Request) (data, error) {
	p := clockProps(r.Context())
	tz := p["Timezone"]
	if tz == "" {
		if target, err := os.Readlink("/etc/localtime"); err == nil {
			_, tz, _ = strings.Cut(target, "zoneinfo/")
		}
	}
	loc, err := time.LoadLocation(tz)
	if tz == "" || err != nil {
		loc = time.Local
	}
	now := time.Now().In(loc)
	hostname, _ := os.Hostname()
	release, _ := os.ReadFile("/etc/os-release")
	kernel, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	passwd, _ := loadText("/etc/passwd")
	return data{
		"hostname": hostname, "os": properties(string(release))["PRETTY_NAME"], "kernel": strings.TrimSpace(string(kernel)),
		"arch": runtime.GOARCH, "cores": runtime.NumCPU(),
		"time": now.Format("2006-01-02T15:04:05"), "offset": now.Format("-07:00"), "timezone": tz,
		"ntp": p["NTP"] == "yes", "canNTP": p["CanNTP"] == "yes", "synchronized": p["NTPSynchronized"] == "yes",
		"timedated": p["Timezone"] != "", "zones": timezones(r.Context()), "users": loginUsers(passwd),
		"canPassword": installed("chpasswd"), "canHostname": installed("hostnamectl"),
	}, nil
}

func changeHost(ctx context.Context, c change) error {
	switch c.Action {
	case "hostname":
		if len(c.Value) > 64 || !validDomain(c.Value) {
			return errors.New("主机名只允许字母、数字、连字符及点，最多 64 个字符")
		}
		return run(ctx, "hostnamectl", "set-hostname", c.Value)
	case "timezone":
		if !slices.Contains(timezones(ctx), c.Value) {
			return errors.New("请从本机支持的时区中选择")
		}
		return run(ctx, "timedatectl", "set-timezone", c.Value)
	case "ntp":
		if c.Value != "true" && c.Value != "false" {
			return errAction
		}
		return run(ctx, "timedatectl", "set-ntp", c.Value)
	case "clock":
		t, err := time.Parse("2006-01-02T15:04:05", c.Value)
		if err != nil {
			return errors.New("请输入完整的日期和时间")
		}
		if clockProps(ctx)["NTP"] == "yes" {
			return errors.New("请先关闭自动校时")
		}
		return run(ctx, "timedatectl", "set-time", t.Format(time.DateTime))
	case "password":
		passwd, err := loadText("/etc/passwd")
		if err != nil || !slices.Contains(loginUsers(passwd), c.Name) {
			return errors.New("请选择本地登录账户")
		}
		if c.Value == "" || strings.ContainsAny(c.Value, ":\r\n\x00") {
			return errors.New("请输入密码，不能含冒号、换行或空字符")
		}
		// Do not pass the password as an argument, write it to a file or
		// return program output. chpasswd reads a single record on stdin.
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "chpasswd")
		cmd.Stdin = strings.NewReader(c.Name + ":" + c.Value + "\n")
		if err := cmd.Run(); err != nil {
			return errors.New("系统密码修改失败，请检查密码策略和账户状态")
		}
		return nil
	default:
		return errAction
	}
}
