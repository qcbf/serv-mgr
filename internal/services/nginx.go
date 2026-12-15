package services

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"serv-mgr/internal/httpx"
)

const (
	configDir  = "/etc/nginx/conf.d"
	challenges = "/var/lib/serv-mgr-acme"
	logDir     = "/var/log/nginx/"
	prefix     = "serv-mgr-"
	marker     = "# serv-mgr v1 "
)

type site struct {
	Domain string `json:"domain"`
	Kind   string `json:"kind"`
	Target string `json:"target"`
	HTTPS  bool   `json:"https"`
	SPA    bool   `json:"spa,omitempty"`
}

var (
	dnsLabel   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	staticRoot = regexp.MustCompile(`^(/[\pL\pN_-][\pL\pN._-]*){2,}$`)
)

func dnsName(host string) bool {
	if len(host) > 220 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validDomain(domain string) bool {
	return dnsName(domain) && strings.Contains(domain, ".") && net.ParseIP(domain) == nil
}

func (s site) validate() error {
	if !validDomain(s.Domain) {
		return errors.New("请输入完整域名，国际化域名请使用 Punycode")
	}
	switch s.Kind {
	case "static":
		if !staticRoot.MatchString(s.Target) || len(s.Target) > 4095 {
			return errors.New("请输入网站子目录的绝对路径，如 /var/www/example.com，目录名可含中文、字母、数字、点、下划线和连字符")
		}
	case "proxy":
		// Reconstruct and compare the URL to reject credentials, paths, variables,
		// query strings, escapes and non-canonical forms before templating.
		u, err := url.Parse(s.Target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Scheme+"://"+u.Host != s.Target ||
			(!dnsName(u.Hostname()) && net.ParseIP(u.Hostname()) == nil) || strings.HasSuffix(u.Host, ":") {
			return errors.New("代理地址只支持 http(s)://主机[:端口]，不包含路径或账号")
		}
		if u.Port() != "" {
			port, err := strconv.Atoi(u.Port())
			if err != nil || port < 1 || port > 65535 {
				return errors.New("代理端口超出范围")
			}
		}
	default:
		return errors.New("请选择静态网站或反向代理")
	}
	return nil
}

// The validated metadata and Nginx text move together in one atomic rename.
// Hand-edited configurations are never silently replaced.
func (s site) render() ([]byte, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	meta, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(&b, "%s%s\n", marker, meta)
	conn := fmt.Sprintf("$sm_upgrade_%x", sha256.Sum256([]byte(s.Domain)))[:24]
	if s.Kind == "proxy" {
		fmt.Fprintf(&b, "map $http_upgrade %s {\n    default upgrade;\n    '' close;\n}\n", conn)
	}
	head := func(listen string) {
		fmt.Fprintf(&b, `server {
    listen %s;
    server_name %s;
    access_log %s%s%s.access.log;
    error_log %s%s%s.error.log;
`, listen, s.Domain, logDir, prefix, s.Domain, logDir, prefix, s.Domain)
	}
	head("80")
	fmt.Fprintf(&b, `    location ^~ /.well-known/acme-challenge/ {
        root %s;
        default_type text/plain;
        try_files $uri =404;
    }
`, challenges)
	if s.HTTPS {
		fmt.Fprintf(&b, "    location / { return 308 https://%s$request_uri; }\n}\n", s.Domain)
		head("443 ssl")
		dir := "/etc/letsencrypt/live/" + prefix + s.Domain
		fmt.Fprintf(&b, `    ssl_certificate %s/fullchain.pem;
    ssl_certificate_key %s/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
`, dir, dir)
	}
	if s.Kind == "static" {
		fallback := "=404"
		if s.SPA {
			fallback = "/index.html"
		}
		fmt.Fprintf(&b, `    root %s;
    index index.html index.htm;
    disable_symlinks on;
    location ~ /\. { deny all; }
    location / { try_files $uri $uri/ %s; }
`, s.Target, fallback)
	} else {
		fmt.Fprintf(&b, `    location / {
        proxy_pass %s;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection %s;
`, s.Target, conn)
		if strings.HasPrefix(s.Target, "https://") {
			b.WriteString(`        proxy_ssl_server_name on;
        proxy_ssl_verify on;
        proxy_ssl_verify_depth 4;
        proxy_ssl_trusted_certificate /etc/ssl/certs/ca-certificates.crt;
`)
		}
		b.WriteString("    }\n")
	}
	b.WriteString("}\n")
	return b.Bytes(), nil
}

func configPath(domain string) string {
	return filepath.Join(configDir, prefix+domain+".conf")
}

func readSite(name, domain string) (site, []byte, error) {
	var s site
	fi, err := os.Lstat(name)
	if err != nil {
		return s, nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 16<<10 {
		return s, nil, errors.New("网站配置并非普通文件或文件过大")
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return s, nil, err
	}
	header, _, _ := bytes.Cut(data, []byte("\n"))
	if !bytes.HasPrefix(header, []byte(marker)) || json.Unmarshal(header[len(marker):], &s) != nil || s.Domain != domain {
		return site{}, nil, errors.New("无法确认网站配置归属")
	}
	check, err := s.render()
	if err != nil || !bytes.Equal(check, data) {
		return site{}, nil, errors.New("配置已被手工修改，为保护更改，已暂停管理")
	}
	return s, data, nil
}

// Use the same directory for staging so the validated version is never
// partially visible to Nginx. Creation fails if another file has appeared.
func replaceFile(name string, data []byte, create bool) error {
	if data == nil {
		return os.Remove(name)
	}
	tmp, err := os.CreateTemp(filepath.Dir(name), ".serv-mgr-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if create {
		return os.Link(tmp.Name(), name)
	}
	return os.Rename(tmp.Name(), name)
}

// If validation or reload fails, restore the previous file even when the
// browser request was cancelled. Report a failed restoration separately.
func commitConfig(name string, before, after []byte, apply func() error) error {
	if before != nil {
		cur, err := os.ReadFile(name)
		if err != nil || !bytes.Equal(cur, before) {
			return errors.New("网站配置已变化，请刷新后重试")
		}
	}
	if err := replaceFile(name, after, before == nil); err != nil {
		return err
	}
	if err := apply(); err != nil {
		if e := replaceFile(name, before, after == nil); e != nil {
			return fmt.Errorf("%v。恢复配置失败，请立即检查 %s (%w)", err, name, e)
		}
		return fmt.Errorf("已回滚网站配置。%w", err)
	}
	return nil
}

func checkAndReload(ctx context.Context, domain string) error {
	const timeout = 15 * time.Second
	if err := command(ctx, timeout, "nginx", "-t"); err != nil {
		return err
	}
	if domain != "" {
		// Never return the dumped configuration to a browser.
		out, err := httpx.Run(ctx, timeout, "nginx", "-T")
		if err != nil || !strings.Contains(out, "# configuration file "+configPath(domain)+":") {
			return errors.New("无法确认 Nginx 加载了此网站，请检查 nginx.conf 的 conf.d/*.conf 引用")
		}
		if strings.Contains(out, `conflicting server name "`+domain+`"`) {
			return errors.New("Nginx 已有相同域名的站点")
		}
	}
	return command(ctx, timeout, "nginx", "-s", "reload")
}

func ensureRoot(path string) error {
	root, err := os.OpenRoot("/")
	if err != nil {
		return err
	}
	// Walk one level at a time. Never create directories through a symlink.
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if err := root.Mkdir(part, 0755); err != nil && !os.IsExist(err) {
			root.Close()
			return err
		}
		info, err := root.Lstat(part)
		if err != nil || !info.IsDir() {
			root.Close()
			return errors.New("静态目录必须是实际目录，不能含符号链接")
		}
		next, err := root.OpenRoot(part)
		root.Close()
		if err != nil {
			return err
		}
		root = next
	}
	return root.Close()
}

func changeSite(ctx context.Context, s site, old []byte, remove bool) error {
	var next []byte
	domain := s.Domain
	if !remove {
		data, err := s.render()
		if err != nil {
			return err
		}
		if s.Kind == "static" {
			if err := ensureRoot(s.Target); err != nil {
				return err
			}
		}
		next = data
	} else {
		domain = ""
	}
	return commitConfig(configPath(s.Domain), old, next, func() error { return checkAndReload(ctx, domain) })
}

func tailLog(name string) (string, error) {
	info, err := os.Lstat(name)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("日志文件不是普通文件")
	}
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	const bound = 96 << 10
	if info.Size() > bound {
		if _, err := f.Seek(-bound, io.SeekEnd); err != nil {
			return "", err
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, bound))
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) > 200 {
		lines = lines[len(lines)-200:]
	}
	return strings.Join(lines, "\n"), err
}
