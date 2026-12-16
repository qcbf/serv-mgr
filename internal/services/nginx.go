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
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"serv-mgr/internal/httpx"
)

const (
	configDir     = "/etc/nginx/conf.d"
	challenges    = "/var/lib/serv-mgr-acme"
	logDir        = "/var/log/nginx/"
	prefix        = "serv-mgr-"
	marker        = "# serv-mgr v1 "
	maxConfigSize = 128 << 10
)

type site struct {
	Domain       string      `json:"domain"`
	Kind         string      `json:"kind"`
	Target       string      `json:"target"`
	HTTPS        bool        `json:"https"`
	SPA          bool        `json:"spa,omitempty"`
	Certificate  string      `json:"certificate,omitempty"`
	Proxies      []proxyRule `json:"proxies,omitempty"`
	Index        string      `json:"index,omitempty"`
	MaxBodyMB    *int        `json:"maxBodyMB,omitempty"`
	Gzip         bool        `json:"gzip,omitempty"`
	NoAccessLog  bool        `json:"noAccessLog,omitempty"`
	RedirectCode int         `json:"redirectCode,omitempty"`
	KeepURI      bool        `json:"keepURI,omitempty"`
	IPv6         bool        `json:"ipv6,omitempty"`
	GzipOff      bool        `json:"gzipOff,omitempty"`
	HideVersion  bool        `json:"hideVersion,omitempty"`
	BodyTimeout  int         `json:"bodyTimeout,omitempty"`
	Keepalive    *int        `json:"keepalive,omitempty"`
	CacheMinutes int         `json:"cacheMinutes,omitempty"`
	AutoIndex    bool        `json:"autoIndex,omitempty"`
}

var (
	dnsLabel   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	staticRoot = regexp.MustCompile(`^(/[\pL\pN_-][\pL\pN._-]*){2,}$`)
	indexFile  = regexp.MustCompile(`^[\pL\pN_-][\pL\pN._-]{0,254}$`)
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
	if s.Certificate != "" && (!s.HTTPS || !validID(s.Certificate)) {
		return errors.New("网站证书配置无效")
	}
	if s.MaxBodyMB != nil && (*s.MaxBodyMB < 0 || *s.MaxBodyMB > 1048576) {
		return errors.New("请求体上限应在 0 到 1048576 MiB 之间")
	}
	if s.Gzip && s.GzipOff {
		return errors.New("压缩设置冲突")
	}
	if s.BodyTimeout < 0 || s.BodyTimeout > 86400 || (s.Keepalive != nil && (*s.Keepalive < 0 || *s.Keepalive > 86400)) {
		return errors.New("请求体和连接超时应在 0 至 86400 秒之间")
	}
	if s.CacheMinutes < 0 || s.CacheMinutes > 525600 {
		return errors.New("静态文件缓存时间应在 0 至 525600 分钟之间")
	}
	if s.Kind != "static" && (s.SPA || s.Index != "" || s.AutoIndex || s.CacheMinutes != 0) {
		return errors.New("只有静态网站可以设置首页或单页应用")
	}
	switch s.Kind {
	case "static":
		if !staticRoot.MatchString(s.Target) || len(s.Target) > 4095 {
			return errors.New("请输入网站子目录的绝对路径，如 /var/www/example.com，目录名可含中文、字母、数字、点、下划线和连字符")
		}
		if s.Index != "" {
			if len(s.Index) > 512 {
				return errors.New("首页文件列表过长")
			}
			for _, file := range strings.Split(s.Index, " ") {
				if !indexFile.MatchString(file) {
					return errors.New("首页请填写文件名，多个文件用空格分隔")
				}
			}
		}
	case "proxy":
		if len(s.proxyRules()) == 0 || (s.Target != "" && len(s.Proxies) > 0) {
			return errors.New("请设置反向代理规则")
		}
	case "redirect":
		if _, err := httpTarget(s.Target); err != nil {
			return err
		}
		if len(s.Proxies) > 0 || (s.RedirectCode != 301 && s.RedirectCode != 302 && s.RedirectCode != 307 && s.RedirectCode != 308) {
			return errors.New("请选择有效的重定向状态码，重定向网站不能同时设置代理")
		}
	default:
		return errors.New("请选择网站类型")
	}
	rules := s.proxyRules()
	if len(rules) > 32 {
		return errors.New("每个网站最多设置 32 条代理规则")
	}
	seen := map[string]bool{}
	for i, p := range rules {
		if err := p.validate(); err != nil {
			return fmt.Errorf("第 %d 条反代规则，%w", i+1, err)
		}
		if s.Kind == "static" && p.Path == "/" {
			return errors.New("静态网站的 / 已用于网站目录，请填写子路径")
		}
		if seen[p.Path] {
			return fmt.Errorf("代理路径 %s 重复", p.Path)
		}
		seen[p.Path] = true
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
	rules := s.proxyRules()
	for _, p := range rules {
		if !p.NoWebSocket {
			fmt.Fprintf(&b, "map $http_upgrade %s {\n    default upgrade;\n    '' close;\n}\n", conn)
			break
		}
	}
	access := logDir + prefix + s.Domain + ".access.log"
	if s.NoAccessLog {
		access = "off"
	}
	head := func(listen string) {
		fmt.Fprintf(&b, "server {\n    listen %s;\n", listen)
		if s.IPv6 {
			fmt.Fprintf(&b, "    listen [::]:%s;\n", listen)
		}
		fmt.Fprintf(&b, `    server_name %s;
    access_log %s;
    error_log %s%s%s.error.log;
`, s.Domain, access, logDir, prefix, s.Domain)
		if s.HideVersion {
			b.WriteString("    server_tokens off;\n")
		}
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
		cert, key := dir+"/fullchain.pem", dir+"/privkey.pem"
		if s.Certificate != "" {
			cert = filepath.ToSlash(certificatePath(certificateDir, s.Certificate))
			key = cert
		}
		fmt.Fprintf(&b, `    ssl_certificate %s;
    ssl_certificate_key %s;
    ssl_protocols TLSv1.2 TLSv1.3;
`, cert, key)
	}
	if s.MaxBodyMB != nil {
		fmt.Fprintf(&b, "    client_max_body_size %dm;\n", *s.MaxBodyMB)
	}
	if s.Keepalive != nil {
		fmt.Fprintf(&b, "    keepalive_timeout %ds;\n", *s.Keepalive)
	}
	if s.BodyTimeout > 0 {
		fmt.Fprintf(&b, "    client_body_timeout %ds;\n", s.BodyTimeout)
	}
	if s.GzipOff {
		b.WriteString("    gzip off;\n")
	}
	if s.Gzip {
		b.WriteString("    gzip on;\n    gzip_vary on;\n    gzip_min_length 1024;\n    gzip_types text/plain text/css application/javascript application/json image/svg+xml;\n")
	}
	rootProxy := false
	for _, p := range rules {
		p.render(&b, conn, s.Kind == "static")
		rootProxy = rootProxy || p.Path == "/"
	}
	switch s.Kind {
	case "static":
		index := s.Index
		if index == "" {
			index = "index.html index.htm"
		}
		fallback := "=404"
		if s.SPA {
			first, _, _ := strings.Cut(index, " ")
			fallback = "/" + first
		}
		if s.AutoIndex {
			b.WriteString("    autoindex on;\n")
		}
		cache := ""
		if s.CacheMinutes > 0 {
			cache = fmt.Sprintf("expires %dm; ", s.CacheMinutes)
		}
		fmt.Fprintf(&b, `    root %s;
    index %s;
    disable_symlinks on;
    location ~ /\. { deny all; }
    location / { %stry_files $uri $uri/ %s; }
`, s.Target, index, cache, fallback)
	case "redirect":
		target := s.Target
		if s.KeepURI {
			target = strings.TrimSuffix(target, "/") + "$request_uri"
		}
		fmt.Fprintf(&b, "    location / { return %d %s; }\n", s.RedirectCode, target)
	case "proxy":
		if !rootProxy {
			b.WriteString("    location / { return 404; }\n")
		}
	}
	b.WriteString("}\n")
	if b.Len() > maxConfigSize {
		return nil, errors.New("配置超过 128 KiB，请减少代理规则或缩短路径")
	}
	return b.Bytes(), nil
}

func configPath(domain string) string {
	return filepath.Join(configDir, prefix+domain+".conf")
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
			return errSiteChanged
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
		data, err := renderChange(s, old)
		if err != nil {
			return err
		}
		if old == nil {
			if err := os.MkdirAll(configDir, 0755); err != nil {
				return err
			}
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

func logLines(value string) (int, error) {
	switch value {
	case "50":
		return 50, nil
	case "", "200":
		return 200, nil
	case "500":
		return 500, nil
	case "1000":
		return 1000, nil
	default:
		return 0, errors.New("请选择有效的日志行数")
	}
}

func tailLog(name string, count int) (string, error) {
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
	bound := int64(min(512<<10, max(96<<10, count*512)))
	if info.Size() > bound {
		if _, err := f.Seek(-bound, io.SeekEnd); err != nil {
			return "", err
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, bound))
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) > count {
		lines = lines[len(lines)-count:]
	}
	return strings.Join(lines, "\n"), err
}
