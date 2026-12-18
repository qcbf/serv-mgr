// Package system provides authenticated local host administration. It expects to
// be mounted behind the same authentication and CSRF checks as the terminal.
package system

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"serv-mgr/internal/httpx"
)

type data = map[string]any

// No user-supplied field is interpreted as a shell command.
type change struct {
	Action     string      `json:"action"`
	Confirm    bool        `json:"confirm"`
	EditSystem bool        `json:"editSystem"`
	Name       string      `json:"name"`
	Path       string      `json:"path"`
	Value      string      `json:"value"`
	Version    string      `json:"version"`
	Size       int         `json:"size"`
	Persist    bool        `json:"persist"`
	Mode       string      `json:"mode"`
	RootLogin  string      `json:"rootLogin"`
	Port       int         `json:"port"`
	Interval   *int        `json:"interval"`
	Count      *int        `json:"count"`
	Passphrase string      `json:"passphrase"`
	Policy     *jailPolicy `json:"policy"`
}

type section struct {
	read  func(*http.Request) (data, error)
	write func(context.Context, change) error
}

func Register(lifetime context.Context, mux *http.ServeMux, db *sql.DB) error {
	// Serialize system writes, including asynchronous and scheduled cleanup.
	var lock sync.Mutex
	cleaner, err := newCleanupManager(lifetime, db, &lock)
	if err != nil {
		return err
	}
	if db != nil && runtime.GOOS == "linux" && os.Geteuid() == 0 {
		go cleaner.loop()
	}
	mux.HandleFunc("POST /api/system/cleanup", cleaner.handle)
	sections := map[string]section{
		"host":     {hostInfo, changeHost},
		"network":  {networkInfo, changeNetwork},
		"files":    {directory, changeFile},
		"text":     {textFile, nil},
		"upload":   {checkUpload, nil},
		"ssh":      {sshInfo, changeSSH},
		"fail2ban": {failInfo, changeFail},
		"swap":     {swapInfo, changeSwap},
		"cleanup":  {cleaner.read, nil},
	}
	reads := make(chan struct{}, 4)
	mux.HandleFunc("GET /api/system/{section}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("section")
		s, ok := sections[name]
		if !ok && name != "download" {
			httpx.Error(w, 404, "未知的系统功能")
			return
		}
		if runtime.GOOS != "linux" {
			httpx.JSON(w, data{"platform": runtime.GOOS})
			return
		}
		select {
		case reads <- struct{}{}:
			defer func() { <-reads }()
		default:
			httpx.Error(w, 429, "读取请求过多，请稍后重试")
			return
		}
		if name == "download" {
			download(w, r)
			return
		}
		if name == "cleanup" && r.URL.Query().Has("manifest") {
			cleaner.download(w, r)
			return
		}
		result, err := s.read(r)
		if err != nil {
			httpx.Error(w, 400, err.Error())
			return
		}
		result["platform"] = runtime.GOOS
		result["root"] = os.Geteuid() == 0
		httpx.JSON(w, result)
	})
	mux.HandleFunc("POST /api/system/{section}", func(w http.ResponseWriter, r *http.Request) {
		if runtime.GOOS != "linux" {
			httpx.Error(w, 501, "仅支持 Linux 主机")
			return
		}
		name := r.PathValue("section")
		s, ok := sections[name]
		if (!ok || s.write == nil) && name != "upload" {
			httpx.Error(w, 404, "未知的系统功能")
			return
		}
		if !lock.TryLock() {
			httpx.Error(w, 409, "另一项系统更改正在执行，请稍后重试")
			return
		}
		defer lock.Unlock()
		result := data{"ok": true}
		var err error
		if name == "upload" {
			err = upload(w, r)
		} else {
			var c change
			if !httpx.Decode(w, r, &c) {
				return
			}
			if !c.Confirm {
				httpx.Error(w, 400, "需要确认系统更改")
				return
			}
			if name != "files" && os.Geteuid() != 0 {
				httpx.Error(w, 403, "此更改需要以 root 身份运行面板")
				return
			}
			// Once confirmed, finish multi-step writes even if the browser
			// disconnects during a package update or a service reload.
			ctx, cancel := context.WithTimeout(lifetime, 10*time.Minute)
			defer cancel()
			if name == "ssh" && strings.HasPrefix(c.Action, "key-") {
				w.Header().Set("Cache-Control", "no-store")
				err = changeSSHKey(ctx, c, result)
			} else {
				err = s.write(ctx, c)
			}
		}
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errUploadConflict) {
				status = http.StatusConflict
			}
			httpx.Error(w, status, err.Error())
			return
		}
		httpx.JSON(w, result)
	})
	return nil
}

var errAction = errors.New("不支持此操作")

func installed(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func command(ctx context.Context, d time.Duration, name string, args ...string) (string, error) {
	out, err := httpx.Run(ctx, d, name, args...)
	out = strings.TrimSpace(out)
	if err != nil {
		if len(out) > 1500 {
			out = out[len(out)-1500:]
		}
		return "", fmt.Errorf("%s 执行失败 (%v) %s", name, err, out)
	}
	return out, nil
}

func run(ctx context.Context, name string, args ...string) error {
	_, err := command(ctx, 25*time.Second, name, args...)
	return err
}

func install(ctx context.Context, pkg string) error {
	if !installed("apt-get") {
		return errors.New("自动安装适用于 Debian 和 Ubuntu，请用终端安装 " + pkg)
	}
	if _, err := command(ctx, 4*time.Minute, "apt-get", "-q", "update"); err != nil {
		return err
	}
	args := []string{"-qy", "--no-install-recommends", "install", pkg}
	if pkg == "fail2ban" && installed("journalctl") {
		// On minimal Debian installations sshd often logs only to journald.
		args = append(args, "python3-systemd")
	}
	_, err := command(ctx, 6*time.Minute, "apt-get", args...)
	return err
}
