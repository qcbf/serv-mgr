// Package services exposes local Docker and Nginx management. Each request is
// self-contained; idle panels have no polling loop or open Docker connection.
package services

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

const linux = runtime.GOOS == "linux"

type status struct {
	Installed   bool   `json:"installed"`
	Running     bool   `json:"running"`
	Installable bool   `json:"installable"`
	Version     string `json:"version,omitempty"`
	Issue       string `json:"issue,omitempty"`
}

func Register(ctx context.Context, mux *http.ServeMux, db *sql.DB) error {
	var dockerWrite, siteWrite sync.Mutex
	certs, err := newCertificateManager(ctx, db, &siteWrite)
	if err != nil {
		return err
	}
	mux.HandleFunc("GET /api/docker/{section}", dockerList)
	mux.HandleFunc("POST /api/docker/action", mutate(&dockerWrite, dockerAction))
	mux.HandleFunc("GET /api/sites/{section}", certs.sitesList)
	mux.HandleFunc("POST /api/sites/action", mutate(&siteWrite, certs.sitesAction))
	mux.HandleFunc("POST /api/sites/certificate-action", mutate(&siteWrite, certs.action))
	if linux {
		go certs.run(ctx)
	}
	return nil
}

func mutate(lock *sync.Mutex, fn func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !linux {
			httpx.Error(w, 400, "服务管理仅支持 Linux")
			return
		}
		if !lock.TryLock() {
			httpx.Error(w, 409, "上一项操作仍在执行，请稍后重试")
			return
		}
		defer lock.Unlock()
		fn(w, r)
	}
}

func installed(name string) bool {
	_, err := exec.LookPath(name)
	return linux && err == nil
}

func canInstall() bool {
	_, err := os.Stat("/etc/debian_version")
	return linux && err == nil && installed("apt-get") && installed("systemctl")
}

func command(ctx context.Context, timeout time.Duration, name string, args ...string) error {
	out, err := httpx.Run(ctx, timeout, name, args...)
	if err == nil {
		return nil
	}
	if len(out) > 1600 {
		out = out[len(out)-1600:]
	}
	return fmt.Errorf("%s 执行失败 (%w)\n%s", name, err, strings.TrimSpace(out))
}

var installing sync.Mutex

func install(ctx context.Context, pkg, unit string) error {
	if !canInstall() {
		return errors.New("请在使用 systemd 的 Debian 或 Ubuntu 上安装，其他发行版需自行安装")
	}
	if !installing.TryLock() {
		return errors.New("正在安装其他软件包，请稍后再试")
	}
	defer installing.Unlock()
	// Only call with hardcoded package and service names. No shell or remote scripts.
	for _, args := range [][]string{{"update"}, {"install", "-y", "--no-remove", "-o", "Dpkg::Options::=--force-confold", pkg}} {
		if err := command(ctx, 5*time.Minute, "env", append([]string{"DEBIAN_FRONTEND=noninteractive", "apt-get"}, args...)...); err != nil {
			return err
		}
	}
	return command(ctx, time.Minute, "systemctl", "enable", "--now", unit)
}

func finish(w http.ResponseWriter, err error) {
	if err != nil {
		httpx.Error(w, 400, err.Error())
		return
	}
	httpx.JSON(w, map[string]bool{"ok": true})
}
