package services

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyProxyFile(t *testing.T) {
	const legacy = `# serv-mgr v1 {"domain":"app.example.org","kind":"proxy","target":"http://localhost:8080","https":false}
map $http_upgrade $sm_upgrade_b0bf13b62039 {
    default upgrade;
    '' close;
}
server {
    listen 80;
    server_name app.example.org;
    access_log /var/log/nginx/serv-mgr-app.example.org.access.log;
    error_log /var/log/nginx/serv-mgr-app.example.org.error.log;
    location ^~ /.well-known/acme-challenge/ {
        root /var/lib/serv-mgr-acme;
        default_type text/plain;
        try_files $uri =404;
    }
    location / {
        proxy_pass http://localhost:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $sm_upgrade_b0bf13b62039;
    }
}
`
	name := filepath.Join(t.TempDir(), "site.conf")
	if err := os.WriteFile(name, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	s, _, err := readSite(name, "app.example.org")
	if err != nil || s.proxyRules()[0].Path != "/" {
		t.Fatal("legacy file became unmanageable", err)
	}
}

func TestSiteProxyPaths(t *testing.T) {
	limit := 0
	a := siteInput{Kind: "proxy", Domain: "app.example.org", MaxBodyMB: &limit, Gzip: true,
		Proxies: []proxyRule{
			{Path: "/api", Target: "8080", Timeout: 180, NoBuffer: true},
			{Path: "/api/events/", Target: "http://[::1]:8888/", Host: "$http_host", StripPrefix: true},
			{Path: "/web", Target: "https://app.example.com/v1", Host: "$proxy_host", NoWebSocket: true},
			{Path: "/docs", Target: "8081/path/", Host: "api.example.net:8081"},
		},
	}
	cert := newID()
	s := a.formSite(site{Certificate: cert, HTTPS: true})
	data, err := s.render()
	if err != nil {
		t.Fatal(err)
	}
	body := configBody(data)
	for _, want := range []string{
		"location = /api { return 308 /api/$is_args$args; }",
		"location /api/ {\n        proxy_pass http://127.0.0.1:8080;",
		"location /api/events/ {\n        proxy_pass http://[::1]:8888/;",
		"proxy_pass https://app.example.com/v1/;", "proxy_pass http://127.0.0.1:8081/path/;",
		"proxy_set_header Host $http_host;", "proxy_set_header Host api.example.net:8081;",
		"proxy_set_header Host $proxy_host;", "proxy_read_timeout 180s;", "proxy_send_timeout 180s;",
		"proxy_buffering off;", "proxy_ssl_verify on;", "location / { return 404; }",
		"client_max_body_size 0m;", "gzip on;", "listen 443 ssl;", cert + ".pem;",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	if strings.Count(body, "map $http_upgrade") != 1 || strings.Count(body, "proxy_set_header Upgrade") != 3 {
		t.Fatal("unexpected upgrade directives")
	}
	s.Proxies = append(s.Proxies, proxyRule{Path: "/", Target: "http://localhost"})
	if b, err := s.render(); err != nil || strings.Contains(configBody(b), "return 404;") {
		t.Fatal("root proxy should take over unmatched requests", err)
	}
}

func TestSiteProxyValidation(t *testing.T) {
	for _, bad := range []proxyRule{
		{Path: "api", Target: "80"}, {Path: "/a//b", Target: "80"},
		{Path: "/./", Target: "80"}, {Path: "/foo/../bar", Target: "80"},
		{Path: "/.well-known/acme-challenge/key", Target: "80"},
		{Path: "/bad;}", Target: "80"}, {Path: "/a\n/", Target: "80"},
		{Path: "/api", Target: "https://host/a?x"}, {Path: "/api", Target: "80/v1", StripPrefix: true},
		{Path: "/api", Target: "80/../bad"}, {Path: "/api", Target: "80/%20"},
		{Path: "/api", Target: "80/$host"}, {Path: "/api", Target: "80", Host: "host;"},
		{Path: "/api", Target: "80", Host: "host/test"}, {Path: "/api", Target: "80", Host: "$http_user_agent"},
		{Path: "/api", Target: "80", Timeout: -1}, {Path: "/api", Target: "80", Timeout: 86401},
	} {
		bad.normalize()
		if err := bad.validate(); err == nil {
			t.Errorf("accepted invalid proxy %+v", bad)
		}
	}
	for _, a := range []siteInput{
		{Kind: "proxy"},
		{Kind: "proxy", Proxies: []proxyRule{{Path: "/api/", Target: "80"}, {Path: "/api", Target: "81"}}},
		{Kind: "static", Proxies: []proxyRule{{Path: "/", Target: "80"}}},
		{Kind: "static", Index: "index.html ../file"},
		{Kind: "redirect", Target: "https://new.example.org", RedirectCode: 200},
		{Kind: "redirect", Target: "https://new.example.org/$host", RedirectCode: 301},
	} {
		a.Domain = "demo.test"
		if _, err := a.formSite(site{}).render(); err == nil {
			t.Errorf("accepted invalid site %+v", a)
		}
	}
}

func TestMixedSiteAndRedirect(t *testing.T) {
	a := siteInput{Domain: "demo.test", Kind: "static", Index: "home.html  index.htm", SPA: true, NoAccessLog: true,
		Proxies: []proxyRule{{Path: "/api", Target: "8080", NoWebSocket: true}}}
	b, err := a.formSite(site{}).render()
	body := configBody(b)
	if err != nil || strings.Contains(body, "map $http_upgrade") || !strings.Contains(body, "proxy_pass http://127.0.0.1:8080;") ||
		!strings.Contains(body, "index home.html index.htm;") || !strings.Contains(body, "$uri/ /home.html;") || !strings.Contains(body, "access_log off;") {
		t.Fatal(body, err)
	}
	a = siteInput{Domain: "demo.test", Kind: "redirect", Target: "https://new.example.org/docs/", KeepURI: true, RedirectCode: 308}
	b, err = a.formSite(site{}).render()
	if err != nil || !strings.Contains(configBody(b), "location / { return 308 https://new.example.org/docs$request_uri; }") {
		t.Fatal(string(b), err)
	}
}

func TestConfigEditor(t *testing.T) {
	s := site{Domain: "demo.test", Kind: "proxy", Proxies: []proxyRule{{Path: "/", Target: "http://localhost"}}}
	data, err := s.render()
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "site.conf")
	write := func(b []byte) {
		t.Helper()
		if err := os.WriteFile(name, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(data)
	f, err := readSiteFile(name, s.Domain)
	if err != nil || f.custom() {
		t.Fatal("generated site", err)
	}
	revision := siteRevision(data)
	for _, bad := range []string{" ", "\x00", strings.Repeat("a", maxConfigSize)} {
		if _, err := f.edited(bad, revision); err == nil {
			t.Fatal("accepted invalid editor text")
		}
	}
	edited, err := f.edited("# custom\r\n"+configBody(data), revision)
	if err != nil {
		t.Fatal(err)
	}
	write(edited)
	if restored, raw, err := readSite(name, s.Domain); err != nil || restored.Domain != s.Domain || !bytes.Equal(raw, edited) {
		t.Fatal("custom site should remain editable", err)
	}
	f, err = readSiteFile(name, s.Domain)
	if err != nil || !f.custom() || !strings.HasPrefix(configBody(f.data), "# custom\n") {
		t.Fatal("cannot reopen", err)
	}
	if _, err := f.edited("stale", revision); !errors.Is(err, errSiteChanged) {
		t.Fatal("missing conflict", err)
	}
	restored, err := f.edited(configBody(f.generated), siteRevision(f.data))
	if err != nil || !bytes.Equal(restored, data) {
		t.Fatal("restore changed generated file", err)
	}
	if _, err := readSiteFile(name, "other.test"); err == nil {
		t.Fatal("accepted wrong domain")
	}
	for _, invalid := range [][]byte{data[1:], bytes.Replace(data, []byte(marker), []byte(marker+" "), 1), append(data, 0), make([]byte, maxConfigSize+1)} {
		write(invalid)
		if _, err := readSiteFile(name, s.Domain); err == nil {
			t.Fatal("accepted invalid site file")
		}
	}
}
