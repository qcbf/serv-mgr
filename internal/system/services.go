package system

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"serv-mgr/internal/hostcmd"
)

var jailPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$")

func jailNames(text string) []string {
	result := []string{}
	for line := range strings.SplitSeq(text, "\n") {
		_, s, ok := strings.Cut(line, "Jail list:")
		if !ok {
			continue
		}
		for name := range strings.SplitSeq(s, ",") {
			name = strings.TrimSpace(name)
			if jailPattern.MatchString(name) {
				result = append(result, name)
			}
		}
	}
	return result
}

func jailStatus(out string) data {
	info := data{"ips": []string{}}
	for line := range strings.SplitSeq(out, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch {
		case strings.HasSuffix(key, "Currently failed"):
			info["failed"] = value
		case strings.HasSuffix(key, "Currently banned"):
			info["banned"] = value
		case strings.HasSuffix(key, "Total failed"):
			info["totalFailed"] = value
		case strings.HasSuffix(key, "Total banned"):
			info["totalBanned"] = value
		case strings.HasSuffix(key, "Banned IP list"):
			ips := []string{}
			for _, ip := range strings.Fields(value) {
				if _, err := netip.ParseAddr(ip); err == nil {
					ips = append(ips, ip)
				}
				if len(ips) >= 500 {
					break
				}
			}
			info["ips"] = ips
		}
	}
	return info
}

func failInfo(r *http.Request) (data, error) {
	if !installed("fail2ban-client") {
		return data{"installed": false, "apt": installed("apt-get")}, nil
	}
	ctx := r.Context()
	out, err := hostcmd.Output(ctx, 6*time.Second, "fail2ban-client", "status")
	if err != nil {
		return data{"installed": true, "active": false, "error": err.Error()}, nil
	}
	names := jailNames(out)
	d := data{"installed": true, "active": true, "jails": names}
	if len(names) == 0 {
		return d, nil
	}
	name := r.URL.Query().Get("name")
	if !slices.Contains(names, name) {
		name = names[0]
	}
	status, err := hostcmd.Output(ctx, 6*time.Second, "fail2ban-client", "status", name)
	if err != nil {
		return nil, err
	}
	d["jail"] = name
	d["status"] = jailStatus(status)
	if current, err := readJail(ctx, name); err != nil {
		d["policyError"] = err.Error()
	} else {
		d["policy"], d["version"], d["override"] = current.policy, current.version(), current.body != ""
	}
	return d, nil
}

func changeFail(ctx context.Context, c change) error {
	switch c.Action {
	case "install":
		if installed("fail2ban-client") {
			return errors.New("Fail2ban 已安装")
		}
		return install(ctx, "fail2ban")
	case "start":
		return run(ctx, "systemctl", "enable", "--now", "fail2ban.service")
	case "stop":
		return run(ctx, "systemctl", "stop", "fail2ban.service")
	case "reload":
		if err := run(ctx, "fail2ban-client", "-t"); err != nil {
			return err
		}
		return run(ctx, "fail2ban-client", "reload")
	case "policy", "reset-policy":
		return changeJail(ctx, c)
	case "ban", "unban":
		ip, err := netip.ParseAddr(c.Value)
		if err != nil || ip.Zone() != "" || !jailPattern.MatchString(c.Name) {
			return errAction
		}
		out, err := hostcmd.Output(ctx, 6*time.Second, "fail2ban-client", "status")
		if err != nil {
			return err
		}
		if !slices.Contains(jailNames(out), c.Name) {
			return errors.New("找不到该防护规则，请刷新状态")
		}
		return run(ctx, "fail2ban-client", "set", c.Name, c.Action+"ip", ip.String())
	default:
		return errAction
	}
}
