package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type proxyRule struct {
	Path            string `json:"path"`
	Target          string `json:"target"`
	StripPrefix     bool   `json:"stripPrefix,omitempty"`
	Host            string `json:"host,omitempty"`
	Timeout         int    `json:"timeout,omitempty"`
	NoWebSocket     bool   `json:"noWebSocket,omitempty"`
	NoBuffer        bool   `json:"noBuffer,omitempty"`
	ConnectTimeout  int    `json:"connectTimeout,omitempty"`
	NoRequestBuffer bool   `json:"noRequestBuffer,omitempty"`
	ReadTimeout     int    `json:"readTimeout,omitempty"`
	SendTimeout     int    `json:"sendTimeout,omitempty"`
}

var urlPath = regexp.MustCompile(`^(/[a-zA-Z0-9_~.-]+)*/?$`)

func validURLPath(path string) bool {
	if len(path) > 1024 || !urlPath.MatchString(path) {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

// Only template canonical HTTP URLs. In particular, never interpret variables,
// escaped delimiters, credentials, query strings or fragments as Nginx syntax.
func httpTarget(target string) (*url.URL, error) {
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Scheme+"://"+u.Host+u.Path != target || !validURLPath(u.Path) ||
		(!dnsName(u.Hostname()) && net.ParseIP(u.Hostname()) == nil) || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("请输入 HTTP 或 HTTPS 地址，可带路径，不含账号、参数或片段")
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("端口超出范围")
		}
	}
	return u, nil
}

func proxyTarget(value string) string {
	target := strings.TrimSpace(value)
	if target == "" || strings.Contains(target, "://") {
		return target
	}
	host, _, _ := strings.Cut(target, "/")
	if host != "" && strings.Trim(host, "0123456789") == "" {
		target = "127.0.0.1:" + target
	}
	return "http://" + target
}

func probeProxyTarget(ctx context.Context, target string) (int, error) {
	target = proxyTarget(strings.TrimSpace(target))
	u, err := httpTarget(target)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, errors.New("无法创建上游测试请求")
	}
	req.Header.Set("User-Agent", "serv-mgr upstream check")
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("无法连接上游：%w", err)
	}
	defer resp.Body.Close()
	_, _ = io.CopyN(io.Discard, resp.Body, 4096)
	return resp.StatusCode, nil
}

func (p *proxyRule) normalize() {
	p.Path = strings.TrimSpace(p.Path)
	if p.Path != "" && !strings.HasSuffix(p.Path, "/") {
		p.Path += "/"
	}
	p.Target = proxyTarget(p.Target)
	if u, err := httpTarget(p.Target); err == nil {
		if u.Path == "/" {
			p.Target = strings.TrimSuffix(p.Target, "/")
		} else if u.Path != "" && !strings.HasSuffix(u.Path, "/") {
			p.Target += "/"
		}
	}
	p.Host = strings.TrimSpace(p.Host)
}

func (p proxyRule) validate() error {
	if !strings.HasSuffix(p.Path, "/") || !validURLPath(p.Path) {
		return errors.New("代理路径请以 / 开头，如 /api/，仅支持字母、数字和 -._~，不能包含空段或相对路径")
	}
	if strings.HasPrefix(p.Path, "/.well-known/acme-challenge/") {
		return errors.New("此路径已保留给证书验证")
	}
	u, err := httpTarget(p.Target)
	if err != nil {
		return err
	}
	if u.Path != "" && (!strings.HasSuffix(u.Path, "/") || p.StripPrefix) {
		return errors.New("上游路径应以 / 结尾，指定后将自动替换代理路径")
	}
	switch p.Host {
	case "", "$host", "$http_host", "$proxy_host":
	default:
		if h, err := httpTarget("http://" + p.Host); err != nil || h.Path != "" {
			return errors.New("自定义 Host 请填写主机名，可带端口")
		}
	}
	if p.Timeout < 0 || p.Timeout > 86400 || p.ReadTimeout < 0 || p.ReadTimeout > 86400 || p.SendTimeout < 0 || p.SendTimeout > 86400 || (p.Timeout > 0 && (p.ReadTimeout > 0 || p.SendTimeout > 0)) {
		return errors.New("读写超时请填写 1 至 86400 秒，留空使用默认值")
	}
	if p.ConnectTimeout < 0 || p.ConnectTimeout > 86400 {
		return errors.New("连接超时请填写 1 至 86400 秒")
	}
	return nil
}

func (s site) proxyRules() []proxyRule {
	// Legacy v1 metadata held a single root proxy in target. Render it byte
	// for byte so updating the panel never puts those sites in manual mode.
	if s.Kind == "proxy" && len(s.Proxies) == 0 && s.Target != "" {
		return []proxyRule{{Path: "/", Target: s.Target}}
	}
	return s.Proxies
}

func (p proxyRule) render(b *bytes.Buffer, conn string, static bool) {
	if p.Path != "/" {
		fmt.Fprintf(b, "    location = %s { return 308 %s$is_args$args; }\n", strings.TrimSuffix(p.Path, "/"), p.Path)
	}
	target := p.Target
	if p.StripPrefix {
		target += "/"
	}
	host := p.Host
	if host == "" {
		host = "$host"
	}
	location := p.Path
	if static {
		// The deny-dotfiles regex only applies to files in the static root.
		location = "^~ " + location
	}
	fmt.Fprintf(b, `    location %s {
        proxy_pass %s;
        proxy_http_version 1.1;
        proxy_set_header Host %s;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
`, location, target, host)
	if !p.NoWebSocket {
		fmt.Fprintf(b, "        proxy_set_header Upgrade $http_upgrade;\n        proxy_set_header Connection %s;\n", conn)
	}
	// Legacy metadata used a single timeout for both directions.
	read, send := p.ReadTimeout, p.SendTimeout
	if p.Timeout != 0 {
		read, send = p.Timeout, p.Timeout
	}
	if read > 0 {
		fmt.Fprintf(b, "        proxy_read_timeout %ds;\n", read)
	}
	if send > 0 {
		fmt.Fprintf(b, "        proxy_send_timeout %ds;\n", send)
	}
	if p.NoBuffer {
		b.WriteString("        proxy_buffering off;\n")
	}
	if p.NoRequestBuffer {
		b.WriteString("        proxy_request_buffering off;\n")
	}
	if p.ConnectTimeout > 0 {
		fmt.Fprintf(b, "        proxy_connect_timeout %ds;\n", p.ConnectTimeout)
	}
	if strings.HasPrefix(p.Target, "https://") {
		b.WriteString(`        proxy_ssl_server_name on;
        proxy_ssl_verify on;
        proxy_ssl_verify_depth 4;
        proxy_ssl_trusted_certificate /etc/ssl/certs/ca-certificates.crt;
`)
	}
	b.WriteString("    }\n")
}
