package services

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"serv-mgr/internal/hostcmd"
	"serv-mgr/internal/httpx"
	"serv-mgr/internal/system"
)

// Only choose files on the server. The browser supplies a scope, never a path.
func nginxFile(ctx context.Context, scope string) (string, error) {
	switch scope {
	case "main":
		out, err := hostcmd.Run(ctx, 5*time.Second, "nginx", "-V")
		if err != nil {
			return "", err
		}
		for _, arg := range strings.Fields(out) {
			if path, ok := strings.CutPrefix(arg, "--conf-path="); ok && filepath.IsAbs(path) {
				return filepath.Clean(path), nil
			}
		}
		return "/etc/nginx/nginx.conf", nil
	case "default":
		// Follow the distro's conventional sites-enabled/default link only to
		// its fixed sites-available target. Do not replace the link itself.
		for _, path := range []string{"/etc/nginx/sites-enabled/default", "/etc/nginx/conf.d/default.conf", "/etc/nginx/http.d/default.conf"} {
			info, err := os.Lstat(path)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return "", err
			}
			if info.Mode().IsRegular() {
				return path, nil
			}
			if target, err := filepath.EvalSymlinks(path); err == nil && target == "/etc/nginx/sites-available/default" {
				return target, nil
			}
			return "", errors.New("默认站点文件类型或链接目标不受支持")
		}
		return "", errors.New("未找到独立的默认站点。请检查主配置及其 include 中的 default_server，未指定时由该端口的首个 server 响应")
	}
	return "", errors.New("未知的 Nginx 配置类型")
}

var globalOptions = []struct{ scope, name, pattern string }{
	{"", "worker_processes", "auto|[1-9][0-9]{0,5}"},
	{"events", "worker_connections", "[1-9][0-9]{0,8}"},
	{"http", "client_max_body_size", "[0-9]{1,9}[kKmMgG]?"},
	{"http", "keepalive_timeout", "[0-9]{1,8}(ms|s|m|h)?"},
	{"http", "client_body_timeout", "[0-9]{1,8}(ms|s|m|h)?"},
	{"http", "send_timeout", "[0-9]{1,8}(ms|s|m|h)?"},
	{"http", "gzip", "on|off"},
	{"http", "sendfile", "on|off"},
	{"http", "server_tokens", "on|off|build"},
}

func globalFields(src string, updates map[string]string) (string, map[string]string, error) {
	root, err := parseNginx(src)
	if err != nil {
		return "", nil, err
	}
	fields := map[string]string{}
	var changes []textChange
	handled := 0
	for _, option := range globalOptions {
		parent := root
		depth := 0
		if option.scope != "" {
			depth = 1
			parent, err = root.find(option.scope)
			if err != nil {
				return "", nil, err
			}
			if parent == nil || !parent.block {
				continue
			}
		}
		key := option.name
		existing, err := parent.find(key)
		if err != nil {
			return "", nil, err
		}
		value := parent.value(key)
		fields[key] = value
		next, ok := updates[key]
		if !ok {
			continue
		}
		handled++
		next = strings.TrimSpace(next)
		if next == value {
			continue
		}
		text := ""
		if next != "" {
			if ok, _ := regexp.MatchString("^("+option.pattern+")$", next); !ok {
				return "", nil, fmt.Errorf("%s 的值无效", key)
			}
			text = key + " " + next + ";"
		}
		if existing == nil {
			changes = append(changes, insertion(src, parent, text, depth))
		} else {
			if existing.block || strings.Contains(existing.raw, "#") {
				return "", nil, fmt.Errorf("请在正文中编辑 %s，以保留内部注释", key)
			}
			changes = append(changes, textChange{existing.start, existing.end, text})
		}
		fields[key] = next
	}
	if handled != len(updates) {
		return "", nil, errors.New("未知选项或主配置中缺少对应的配置块")
	}
	content, err := applyText(src, changes)
	return content, fields, err
}

func globalEditor(w http.ResponseWriter, r *http.Request) {
	path, err := nginxFile(r.Context(), r.URL.Query().Get("scope"))
	if err != nil {
		httpx.Error(w, 400, err.Error())
		return
	}
	src, err := system.ReadConfigText(path)
	if err != nil {
		httpx.Error(w, 400, err.Error())
		return
	}
	httpx.JSON(w, map[string]any{"path": path, "content": src, "revision": siteRevision([]byte(path + "\x00" + src))})
}

func (a siteInput) globalAction(w http.ResponseWriter, r *http.Request) {
	if len(a.Content) > maxConfigSize || strings.TrimSpace(a.Content) == "" || strings.ContainsRune(a.Content, 0) {
		httpx.Error(w, 400, "请输入 128 KiB 以内的 Nginx 配置")
		return
	}
	if a.Op == "preview-global" {
		src, fields, err := globalFields(a.Content, a.Directives)
		if err != nil {
			httpx.Error(w, 400, err.Error())
			return
		}
		httpx.JSON(w, map[string]any{"content": src, "fields": fields})
		return
	}
	ctx := r.Context()
	path, err := nginxFile(ctx, a.Scope)
	if err != nil {
		httpx.Error(w, 400, err.Error())
		return
	}
	before, err := system.ReadConfigText(path)
	if err != nil {
		httpx.Error(w, 400, err.Error())
		return
	}
	if siteRevision([]byte(path+"\x00"+before)) != a.Revision {
		httpx.Error(w, 409, errSiteChanged.Error())
		return
	}
	running := nginxState(ctx).Running
	if err = system.UpdateConfigText(path, before, a.Content); err != nil {
		httpx.Error(w, 400, err.Error())
		return
	}
	if running {
		err = checkAndReload(ctx, "")
	} else {
		err = hostcmd.Check(ctx, 15*time.Second, "nginx", "-t")
	}
	if err != nil {
		if restore := system.UpdateConfigText(path, a.Content, before); restore != nil {
			httpx.Error(w, 500, fmt.Sprintf("%v。恢复失败，请立即检查 %s，%v", err, path, restore))
		} else {
			httpx.Error(w, 400, "已回滚 Nginx 配置。"+err.Error())
		}
		return
	}
	httpx.JSON(w, map[string]bool{"reloaded": running})
}
