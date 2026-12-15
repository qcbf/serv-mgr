package services

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"time"

	"serv-mgr/internal/httpx"
)

type siteRow struct {
	site
	Issue   string `json:"issue,omitempty"`
	Issuer  string `json:"issuer,omitempty"`
	Expires int64  `json:"expires,omitempty"`
}

func certInfo(domain string) (string, int64, error) {
	data, err := os.ReadFile("/etc/letsencrypt/live/" + prefix + domain + "/cert.pem")
	if err != nil {
		return "", 0, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return "", 0, errors.New("证书 PEM 数据无效")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", 0, err
	}
	if err = cert.VerifyHostname(domain); err != nil {
		return "", 0, err
	}
	return cert.Issuer.CommonName, cert.NotAfter.Unix(), nil
}

func managedSites() ([]siteRow, error) {
	entries, err := os.ReadDir(configDir)
	if err != nil {
		return nil, err
	}
	rows := []siteRow{}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) || !strings.HasSuffix(entry.Name(), ".conf") {
			continue
		}
		domain := strings.TrimSuffix(strings.TrimPrefix(entry.Name(), prefix), ".conf")
		if !validDomain(domain) {
			continue
		}
		row := siteRow{site: site{Domain: domain}}
		s, _, err := readSite(configPath(domain), domain)
		if err != nil {
			row.Issue = err.Error()
		} else {
			row.site = s
			if s.HTTPS {
				row.Issuer, row.Expires, err = certInfo(domain)
				if err != nil {
					row.Issue = "证书读取失败，" + err.Error()
				}
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func unitActive(ctx context.Context, unit string) bool {
	_, err := httpx.Run(ctx, 4*time.Second, "systemctl", "is-active", "--quiet", unit)
	return err == nil
}

func nginxState(ctx context.Context) status {
	s := status{Installed: installed("nginx"), Installable: canInstall()}
	if !s.Installed {
		return s
	}
	out, err := httpx.Run(ctx, 4*time.Second, "nginx", "-v")
	if err == nil {
		s.Version = strings.TrimSpace(strings.TrimPrefix(out, "nginx version: nginx/"))
	}
	s.Running = unitActive(ctx, "nginx.service")
	if !s.Running {
		// Nginx may have been launched manually without a systemd unit.
		data, err := os.ReadFile("/run/nginx.pid")
		if err == nil {
			pid := strings.TrimSpace(string(data))
			if len(pid) > 0 && len(pid) <= 9 && strings.Trim(pid, "0123456789") == "" {
				comm, _ := os.ReadFile("/proc/" + pid + "/comm")
				s.Running = strings.TrimSpace(string(comm)) == "nginx"
			}
		}
	}
	return s
}

func sitesList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	s := nginxState(ctx)
	reply := map[string]any{"status": s}
	if !s.Installed {
		httpx.JSON(w, reply)
		return
	}
	switch r.PathValue("section") {
	case "list", "certificates", "logs":
		rows, err := managedSites()
		if err != nil {
			httpx.Error(w, 400, err.Error())
			return
		}
		reply["items"] = rows
		if r.PathValue("section") == "certificates" {
			reply["certbot"] = installed("certbot")
			reply["timer"] = installed("certbot") && unitActive(ctx, "certbot.timer")
		}
		if r.PathValue("section") == "logs" {
			domain := r.URL.Query().Get("domain")
			kind := r.URL.Query().Get("kind")
			if kind == "" {
				kind = "access"
			}
			if kind != "access" && kind != "error" {
				httpx.Error(w, 400, "日志类型无效")
				return
			}
			name := kind + ".log"
			if domain != "" {
				if !validDomain(domain) {
					httpx.Error(w, 400, "域名无效")
					return
				}
				if _, _, err := readSite(configPath(domain), domain); err != nil {
					httpx.Error(w, 400, err.Error())
					return
				}
				name = prefix + domain + "." + name
			}
			log, err := tailLog(logDir + name)
			if err != nil {
				httpx.Error(w, 400, err.Error())
				return
			}
			reply["log"] = log
		}
	default:
		httpx.Error(w, 404, "未知的网站资源")
		return
	}
	httpx.JSON(w, reply)
}

type siteInput struct {
	Op, Domain, Kind, Target, Email string
	SPA                             bool
}

// certonly stores the webroot and deploy hook in Certbot's own renewal file.
// A distro timer remains effective even when this panel is offline.
func issue(ctx context.Context, s site, before []byte, email string) error {
	contact := []string{"--register-unsafely-without-email"}
	if email != "" {
		addr, err := mail.ParseAddress(email)
		if err != nil || addr.Address != email || len(email) > 254 || strings.HasPrefix(email, "-") {
			return errors.New("邮箱无效")
		}
		contact = []string{"--email", email}
	}
	if !installed("certbot") {
		return errors.New("请先安装 Certbot")
	}
	if err := os.MkdirAll(challenges, 0755); err != nil {
		return err
	}
	args := []string{"certonly", "--webroot", "--webroot-path", challenges,
		"--non-interactive", "--agree-tos", "--keep-until-expiring",
		"--cert-name", prefix + s.Domain, "-d", s.Domain, "--deploy-hook",
		"/usr/sbin/nginx -t && /usr/sbin/nginx -s reload"}
	if err := command(ctx, 4*time.Minute, "certbot", append(args, contact...)...); err != nil {
		return err
	}
	if _, _, err := certInfo(s.Domain); err != nil {
		return err
	}
	s.HTTPS = true
	return changeSite(ctx, s, before, false)
}

func (a siteInput) apply(ctx context.Context) error {
	switch a.Op {
	case "install":
		return install(ctx, "nginx", "nginx.service")
	case "install-certbot":
		return install(ctx, "certbot", "certbot.timer")
	case "enable-timer":
		return command(ctx, time.Minute, "systemctl", "enable", "--now", "certbot.timer")
	case "disable-timer":
		return command(ctx, time.Minute, "systemctl", "disable", "--now", "certbot.timer")
	case "start-server":
		return command(ctx, time.Minute, "systemctl", "start", "nginx.service")
	case "test":
		return command(ctx, 15*time.Second, "nginx", "-t")
	case "reload":
		return checkAndReload(ctx, "")
	}
	a.Domain = strings.ToLower(strings.TrimSpace(a.Domain))
	if !validDomain(a.Domain) {
		return errors.New("请输入完整域名")
	}
	s, old, err := readSite(configPath(a.Domain), a.Domain)
	if a.Op == "create" {
		if err == nil {
			return errors.New("网站已存在")
		}
		if !os.IsNotExist(err) {
			return err
		}
		s = site{Domain: a.Domain}
	} else if err != nil {
		return err
	}
	switch a.Op {
	case "create", "edit":
		s.Kind = a.Kind
		s.SPA = a.Kind == "static" && a.SPA
		s.Target = a.normalizedTarget()
		return changeSite(ctx, s, old, false)
	case "delete":
		return changeSite(ctx, s, old, true)
	case "issue":
		return issue(ctx, s, old, a.Email)
	case "renew":
		if !s.HTTPS {
			return errors.New("请先申请证书")
		}
		if err := command(ctx, 4*time.Minute, "certbot", "renew", "--non-interactive", "--no-random-sleep-on-renew", "--cert-name", prefix+s.Domain); err != nil {
			return fmt.Errorf("检查续期失败，%w", err)
		}
		return checkAndReload(ctx, s.Domain)
	case "disable-https":
		s.HTTPS = false
		return changeSite(ctx, s, old, false)
	default:
		return errors.New("不支持的网站操作")
	}
}

// A bare port refers to a local service. Preserve explicit upstream schemes.
func (a siteInput) normalizedTarget() string {
	target := strings.TrimSuffix(strings.TrimSpace(a.Target), "/")
	if a.Kind == "static" && strings.TrimSpace(a.Target) == "" {
		return "/var/www/" + a.Domain
	}
	if a.Kind == "proxy" && target != "" && !strings.Contains(target, "://") {
		if strings.Trim(target, "0123456789") == "" {
			target = "127.0.0.1:" + target
		}
		return "http://" + target
	}
	return target
}

func sitesAction(w http.ResponseWriter, r *http.Request) {
	var a siteInput
	if !httpx.Decode(w, r, &a) {
		return
	}
	finish(w, a.apply(r.Context()))
}
