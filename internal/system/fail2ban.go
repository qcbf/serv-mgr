package system

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"serv-mgr/internal/hostcmd"
)

type jailPolicy struct {
	MaxRetry int `json:"maxRetry"`
	FindTime int `json:"findTime"`
	BanTime  int `json:"banTime"`
}

func (p jailPolicy) validate() error {
	if p.MaxRetry < 1 || p.MaxRetry > 1000000 || p.FindTime < 1 || p.FindTime > 2147483647 ||
		(p.BanTime != -1 && p.BanTime < 1) || p.BanTime > 2147483647 {
		return errors.New("请填写正整数，永久封禁时长填 -1，失败次数最多 1000000 次")
	}
	return nil
}

const jailHeader = "# Managed by serv-mgr, Fail2ban jail policy\n"

func (p jailPolicy) render(name string) string {
	return fmt.Sprintf("%s[%s]\nmaxretry = %d\nfindtime = %d\nbantime = %d\n", jailHeader, name, p.MaxRetry, p.FindTime, p.BanTime)
}

type jailConfig struct {
	path, body string
	policy     jailPolicy
}

func (j jailConfig) version() string {
	return digest(j.path + "\n" + j.body + fmt.Sprint(j.policy))
}

func livePolicy(ctx context.Context, name string) (jailPolicy, error) {
	var p jailPolicy
	for _, item := range []struct {
		key string
		dst *int
	}{{"maxretry", &p.MaxRetry}, {"findtime", &p.FindTime}, {"bantime", &p.BanTime}} {
		out, err := hostcmd.Output(ctx, 6*time.Second, "fail2ban-client", "get", name, item.key)
		if err != nil {
			return p, err
		}
		// Older clients may print warnings before the final value.
		*item.dst, err = strconv.Atoi(strings.TrimSpace(out[strings.LastIndex(out, "\n")+1:]))
		if err != nil {
			return p, fmt.Errorf("无法读取 %s 的 %s，%s", name, item.key, out)
		}
	}
	return p, nil
}

func readJail(ctx context.Context, name string) (jailConfig, error) {
	j := jailConfig{path: "/etc/fail2ban/jail.d/zz-serv-mgr-" + name + ".local"}
	var err error
	j.policy, err = livePolicy(ctx, name)
	if err != nil {
		return j, err
	}
	j.body, err = loadText(j.path)
	if os.IsNotExist(err) {
		return j, nil
	}
	if err != nil {
		return j, err
	}
	var saved jailPolicy
	// A hand-edited drop-in must not be overwritten or removed.
	if _, err = fmt.Sscanf(j.body, jailHeader+"["+name+"]\nmaxretry = %d\nfindtime = %d\nbantime = %d\n", &saved.MaxRetry, &saved.FindTime, &saved.BanTime); err != nil || saved.render(name) != j.body {
		return j, fmt.Errorf("请检查 %s，文件已有手工修改", j.path)
	}
	return j, nil
}

func (j jailConfig) replace(before, after string) error {
	dir, err := os.OpenRoot(filepath.Dir(j.path))
	if err != nil {
		return err
	}
	defer dir.Close()
	base := filepath.Base(j.path)
	if after == "" {
		f, _, err := openRegular(dir, base)
		if err != nil {
			return err
		}
		text, err := readText(f)
		f.Close()
		if err != nil || text != before {
			return errors.New("规则文件已变化，请刷新")
		}
		return dir.Remove(base)
	}
	version := ""
	if before != "" {
		version = digest(before)
	}
	return commitFile(dir, base, strings.NewReader(after), fileWriteOptions{mode: 0644, version: version})
}

func (j jailConfig) apply(after string, reload func(verify bool) error) error {
	if err := j.replace(j.body, after); err != nil {
		return err
	}
	if err := reload(true); err != nil {
		if restore := j.replace(after, j.body); restore != nil {
			return fmt.Errorf("%v。恢复规则文件失败，请检查 %s，%w", err, j.path, restore)
		}
		if restore := reload(false); restore != nil {
			return fmt.Errorf("%v。已恢复文件，重新加载旧规则失败，%w", err, restore)
		}
		return fmt.Errorf("已回滚防护规则。%w", err)
	}
	return nil
}

func changeJail(ctx context.Context, c change) error {
	if !jailPattern.MatchString(c.Name) || strings.EqualFold(c.Name, "DEFAULT") || strings.EqualFold(c.Name, "INCLUDES") {
		return errAction
	}
	out, err := hostcmd.Output(ctx, 6*time.Second, "fail2ban-client", "status")
	if err != nil {
		return err
	}
	if !slices.Contains(jailNames(out), c.Name) {
		return errors.New("规则未启用，请刷新")
	}
	j, err := readJail(ctx, c.Name)
	if err != nil {
		return err
	}
	if j.version() != c.Version {
		return errors.New("规则已变化，请刷新后重试")
	}
	after := ""
	if c.Action == "policy" {
		if c.Policy == nil {
			return errAction
		}
		if err := c.Policy.validate(); err != nil {
			return err
		}
		after = c.Policy.render(c.Name)
	} else if j.body == "" {
		return errors.New("该规则没有面板配置")
	}
	if err := os.MkdirAll(filepath.Dir(j.path), 0755); err != nil {
		return err
	}
	return j.apply(after, func(verify bool) error {
		if err := run(ctx, "fail2ban-client", "-t"); err != nil {
			return err
		}
		if err := run(ctx, "fail2ban-client", "reload", c.Name); err != nil {
			return err
		}
		if verify && after != "" {
			p, err := livePolicy(ctx, c.Name)
			if err != nil {
				return err
			}
			if p != *c.Policy {
				return errors.New("生效参数与保存值不一致，请检查其他 .local 文件的优先级")
			}
		}
		return nil
	})
}
