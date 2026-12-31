package services

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"time"

	"serv-mgr/internal/hostcmd"
	"serv-mgr/internal/httpx"
)

type siteRow struct {
	site
	Custom           bool   `json:"custom,omitempty"`
	Deleting         bool   `json:"deleting,omitempty"`
	CleanupDirectory string `json:"cleanupDirectory,omitempty"`
	FormIssue        string `json:"formIssue,omitempty"`
	Revision         string `json:"revision,omitempty"`
	Issue            string `json:"issue,omitempty"`
	Issuer           string `json:"issuer,omitempty"`
	Expires          int64  `json:"expires,omitempty"`
}

func siteCertificate(s site) (*x509.Certificate, error) {
	path := certbotDir + "/live/" + prefix + s.Domain + "/cert.pem"
	if s.Certificate != "" {
		path = certificatePath(certificateDir, s.Certificate)
	}
	cert, err := readCertificate(path)
	if err != nil {
		return nil, err
	}
	if err = cert.VerifyHostname(s.Domain); err != nil {
		return nil, err
	}
	return cert, nil
}

func managedSites(includeDeleting bool) ([]siteRow, error) {
	entries, err := os.ReadDir(configDir)
	if err != nil {
		return nil, err
	}
	rows := []siteRow{}
	for _, entry := range entries {
		name, deleting := strings.CutSuffix(entry.Name(), deletionSuffix)
		if deleting {
			if !includeDeleting || !strings.HasPrefix(name, ".") {
				continue
			}
			name = strings.TrimPrefix(name, ".")
		}
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".conf") {
			continue
		}
		domain := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".conf")
		if !validDomain(domain) {
			continue
		}
		if deleting {
			if _, err := os.Lstat(configPath(domain)); !os.IsNotExist(err) {
				continue
			}
		}
		row := siteRow{site: site{Domain: domain}, Deleting: deleting}
		f, err := readSiteFile(filepath.Join(configDir, entry.Name()), domain)
		if err != nil {
			row.Issue = err.Error()
		} else {
			row.Revision = siteRevision(f.data)
			if includeDeleting {
				row.CleanupDirectory = f.cleanupDirectory()
			}
			row.Custom = f.custom()
			row.site, err = f.form()
			if err != nil {
				row.FormIssue = err.Error()
			}
			if !deleting && f.HTTPS && row.FormIssue == "" {
				cert, err := siteCertificate(f.site)
				if err != nil {
					row.Issue = "证书读取失败，" + err.Error()
				} else {
					row.Issuer, row.Expires = cert.Issuer.CommonName, cert.NotAfter.Unix()
				}
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func unitActive(ctx context.Context, unit string) bool {
	_, err := hostcmd.Run(ctx, 4*time.Second, "systemctl", "is-active", "--quiet", unit)
	return err == nil
}

func nginxState(ctx context.Context) status {
	s := status{Installed: installed("nginx"), Installable: canInstall()}
	if !s.Installed {
		return s
	}
	out, err := hostcmd.Run(ctx, 4*time.Second, "nginx", "-v")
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

func (m *certificateManager) sitesList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	s := nginxState(ctx)
	reply := map[string]any{"status": s}
	if r.PathValue("section") == "certificates" {
		certs, accounts, err := m.list(ctx)
		if err != nil {
			httpx.Error(w, 500, "无法读取证书或 DNS 账号")
			return
		}
		reply["certificates"] = certs
		reply["dnsAccounts"] = accounts
		reply["supported"] = linux
		reply["certbot"] = installed("certbot")
		reply["timer"] = installed("certbot") && unitActive(ctx, "certbot.timer")
	}
	if !s.Installed {
		httpx.JSON(w, reply)
		return
	}
	switch r.PathValue("section") {
	case "global":
		globalEditor(w, r)
		return
	case "config":
		configEditor(w, r)
		return
	case "list", "certificates", "logs":
		rows, err := managedSites(r.PathValue("section") == "list")
		if err != nil {
			if r.PathValue("section") == "certificates" {
				reply["siteIssue"] = "无法读取受管网站，" + err.Error()
				httpx.JSON(w, reply)
				return
			}
			// Keep the main configuration available on installations that
			// haven't set up the panel's conf.d include yet.
			s.Issue = "无法读取受管网站，请检查 /etc/nginx/conf.d 及主配置的 include。" + err.Error()
			reply["status"] = s
		}
		reply["items"] = rows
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
				if _, err := readSiteFile(configPath(domain), domain); err != nil {
					httpx.Error(w, 400, err.Error())
					return
				}
				name = prefix + domain + "." + name
			}
			count, err := logLines(r.URL.Query().Get("tail"))
			if err != nil {
				httpx.Error(w, 400, err.Error())
				return
			}
			log, err := tailLog(logDir+name, count)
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
	Op, Domain, Kind, Target, Email       string
	Path                                  string
	SPA                                   bool
	Index, Revision, Content              string
	Proxies                               []proxyRule
	MaxBodyMB                             *int
	Gzip, NoAccessLog, KeepURI            bool
	RedirectCode                          int
	IPv6, GzipOff, HideVersion, AutoIndex bool
	BodyTimeout, CacheMinutes             int
	Keepalive                             *int
	Scope                                 string
	Directives                            map[string]string
	Purge                                 bool `json:"purge"`
}

// Form and preview only replace user-editable fields. TLS always comes from
// the existing file and can only be changed by the certificate actions.
func (a siteInput) formSite(previous site) site {
	s := site{
		Domain: a.Domain, Kind: a.Kind, HTTPS: previous.HTTPS, Certificate: previous.Certificate,
		MaxBodyMB: a.MaxBodyMB, Gzip: a.Gzip, NoAccessLog: a.NoAccessLog,
		Proxies: a.Proxies,
		IPv6:    a.IPv6, GzipOff: a.GzipOff, HideVersion: a.HideVersion, BodyTimeout: a.BodyTimeout, Keepalive: a.Keepalive,
	}
	switch a.Kind {
	case "static":
		s.Target = a.normalizedTarget()
		s.Index = strings.Join(strings.Fields(a.Index), " ")
		s.SPA = a.SPA
		s.CacheMinutes, s.AutoIndex = a.CacheMinutes, a.AutoIndex
	case "proxy":
		if len(s.Proxies) == 0 && a.Target != "" {
			s.Proxies = []proxyRule{{Path: "/", Target: a.Target}}
		}
	case "redirect":
		s.Target = strings.TrimSpace(a.Target)
		s.RedirectCode, s.KeepURI = a.RedirectCode, a.KeepURI
	}
	for i := range s.Proxies {
		s.Proxies[i].normalize()
	}
	return s
}

func (a siteInput) loadSite() (site, []byte, error) {
	s, data, err := readSite(configPath(a.Domain), a.Domain)
	if a.Op == "create" || (a.Op == "preview" && a.Revision == "") {
		if err == nil {
			return site{}, nil, errors.New("网站已存在")
		}
		if os.IsNotExist(err) {
			if _, err := os.Lstat(siteDeletionPath(a.Domain)); err == nil {
				return site{}, nil, errors.New("请先完成此网站的删除")
			} else if !os.IsNotExist(err) {
				return site{}, nil, err
			}
			return site{Domain: a.Domain}, nil, nil
		}
	}
	if err != nil {
		return site{}, nil, err
	}
	if (a.Revision != "" || a.Op == "edit") && a.Revision != siteRevision(data) {
		return site{}, nil, errSiteChanged
	}
	return s, data, nil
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
	if err := hostcmd.Check(ctx, 4*time.Minute, "certbot", append(args, contact...)...); err != nil {
		return err
	}
	s.Certificate = ""
	if _, err := siteCertificate(s); err != nil {
		return err
	}
	s.HTTPS = true
	return changeSite(ctx, s, before)
}

func (a siteInput) apply(ctx context.Context) error {
	switch a.Op {
	case "install":
		return install(ctx, "nginx", "nginx.service")
	case "install-certbot":
		return install(ctx, "certbot", "certbot.timer")
	case "enable-timer":
		return hostcmd.Check(ctx, time.Minute, "systemctl", "enable", "--now", "certbot.timer")
	case "disable-timer":
		return hostcmd.Check(ctx, time.Minute, "systemctl", "disable", "--now", "certbot.timer")
	case "start-server":
		return hostcmd.Check(ctx, time.Minute, "systemctl", "start", "nginx.service")
	case "test":
		return hostcmd.Check(ctx, 15*time.Second, "nginx", "-t")
	case "reload":
		return checkAndReload(ctx, "")
	}
	if !validDomain(a.Domain) {
		return errors.New("请输入完整域名")
	}
	if a.Op == "save-config" {
		return a.updateFile(ctx)
	}
	s, old, err := a.loadSite()
	if err != nil {
		return err
	}
	switch a.Op {
	case "create", "edit":
		return changeSite(ctx, a.formSite(s), old)
	case "issue":
		return issue(ctx, s, old, a.Email)
	case "renew":
		if !s.HTTPS {
			return errors.New("请先申请证书")
		}
		if s.Certificate != "" {
			return errors.New("请在证书列表中续签这张证书")
		}
		if err := hostcmd.Check(ctx, 4*time.Minute, "certbot", "renew", "--non-interactive", "--no-random-sleep-on-renew", "--cert-name", prefix+s.Domain); err != nil {
			return fmt.Errorf("检查续期失败，%w", err)
		}
		return checkAndReload(ctx, s.Domain)
	case "disable-https":
		s.HTTPS = false
		s.Certificate = ""
		return changeSite(ctx, s, old)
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
	if a.Kind == "proxy" {
		return proxyTarget(target)
	}
	return target
}

func (m *certificateManager) sitesAction(w http.ResponseWriter, r *http.Request) {
	var a siteInput
	if !httpx.Decode(w, r, &a) {
		return
	}
	a.Domain = strings.ToLower(strings.TrimSpace(a.Domain))
	if a.Op == "test-upstream" {
		target := strings.TrimSpace(a.Target)
		if target == "" && validDomain(a.Domain) {
			site, _, err := readSite(configPath(a.Domain), a.Domain)
			if err != nil {
				httpx.Error(w, 400, err.Error())
				return
			}
			rules := site.proxyRules()
			for _, rule := range rules {
				if rule.Path == a.Path || (a.Path == "" && rule.Path == "/") {
					target = rule.Target
					break
				}
			}
		}
		if strings.TrimSpace(target) == "" {
			httpx.Error(w, 400, "请填写上游地址和端口")
			return
		}
		status, err := probeProxyTarget(r.Context(), target)
		if err != nil {
			httpx.Error(w, 400, err.Error())
			return
		}
		httpx.JSON(w, map[string]any{"ok": true, "reachable": true, "status": status})
		return
	}
	if a.Op == "delete" {
		if !validDomain(a.Domain) {
			httpx.Error(w, 400, "请输入完整域名")
			return
		}
		warnings, err := m.deleteSite(r.Context(), a)
		if err != nil || len(warnings) == 0 {
			finish(w, err)
		} else {
			httpx.JSON(w, map[string]any{"ok": true, "warnings": warnings})
		}
		return
	}
	if a.Op == "save-global" || a.Op == "preview-global" {
		a.globalAction(w, r)
		return
	}
	if a.Op == "preview" {
		if !validDomain(a.Domain) {
			httpx.Error(w, 400, "请输入完整域名")
			return
		}
		s, old, err := a.loadSite()
		if err != nil {
			httpx.Error(w, 400, err.Error())
			return
		}
		data, err := renderChange(a.formSite(s), old)
		if err != nil {
			httpx.Error(w, 400, err.Error())
			return
		}
		httpx.JSON(w, map[string]string{"content": configBody(data)})
		return
	}
	finish(w, a.apply(r.Context()))
}
