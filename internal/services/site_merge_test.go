package services

import (
	"bytes"
	"strings"
	"testing"
)

func TestMergeProxyAndTLS(t *testing.T) {
	s := site{Domain: "demo.test", Kind: "proxy", Target: "http://localhost:80"}
	initial, err := s.render()
	if err != nil {
		t.Fatal(err)
	}
	manual := "    # extra location\n    location /health { return 200 \"ready; # { }\"; }\n    add_header X-Forwarded \"\u0024{host}-server\";\n    client_max_body_size 20m;\n"
	src := strings.Replace(string(initial), "    listen 80;", manual+"    listen 80;", 1)
	src = strings.Replace(src, "proxy_pass http://localhost:80;", "proxy_pass http://localhost:99; # changed\n        proxy_set_header X-Custom 'a;b';", 1)
	read := func(raw []byte) site {
		t.Helper()
		f, err := parseSiteFile(raw, s.Domain)
		if err != nil {
			t.Fatal(err)
		}
		form, err := f.form()
		if err != nil {
			t.Fatal(err)
		}
		return form
	}
	form := read([]byte(src))
	if form.MaxBodyMB == nil || *form.MaxBodyMB != 20 || form.Proxies[0].Target != "http://localhost:99" {
		t.Fatal("not reflected", form)
	}
	form.Proxies[0].Target = "http://localhost:123"
	form.Proxies[0].ConnectTimeout = 5
	form.Proxies[0].NoRequestBuffer = true
	form.Keepalive = new(int)
	form.IPv6 = true
	form.HTTPS, form.Certificate = true, newID()
	ready, err := renderChange(form, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{manual, "proxy_pass http://localhost:123; # changed", "proxy_set_header X-Custom 'a;b';", "listen [::]:443 ssl;", "proxy_connect_timeout 5s;", "proxy_request_buffering off;", "keepalive_timeout 0s;", "return 308 https://demo.test"} {
		if !strings.Contains(string(ready), want) {
			t.Errorf("missing %s in %s", want, ready)
		}
	}
	form = read(ready)
	if !form.HTTPS || form.Proxies[0].Target != "http://localhost:123" {
		t.Fatal(form)
	}
	same, err := renderChange(form, ready)
	if err != nil || !bytes.Equal(ready, same) {
		t.Fatal("no-op changed config", err, string(same))
	}
	form.HTTPS, form.Certificate = false, ""
	plain, err := renderChange(form, ready)
	if err != nil || !strings.Contains(string(plain), manual) || strings.Count(configBody(plain), "server {") != 1 {
		t.Fatal("TLS rollback", err, string(plain))
	}
}

func TestMergeKeepsConflictingEdits(t *testing.T) {
	s := site{Domain: "demo.test", Kind: "static", Target: "/var/www/demo"}
	generated, _ := s.render()
	src := strings.Replace(string(generated), "root /var/www/demo;", "root /var/www/new; # comment", 1)
	src = strings.Replace(src, "try_files $uri $uri/ =404;", "try_files $uri $uri/ @custom;", 1)
	f, err := parseSiteFile([]byte(src), s.Domain)
	if err != nil {
		t.Fatal(err)
	}
	form, err := f.form()
	if err != nil || form.Target != "/var/www/new" {
		t.Fatal(form, err)
	}
	form.CacheMinutes = 60
	form.HideVersion = true
	form.AutoIndex = true
	form.BodyTimeout = 60
	form.GzipOff = true
	data, err := renderChange(form, f.data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"root /var/www/new; # comment", "try_files $uri $uri/ @custom;", "expires 60m;", "autoindex on;", "server_tokens off;", "client_body_timeout 60s;", "gzip off;"} {
		if !strings.Contains(string(data), want) {
			t.Fatal(want, string(data))
		}
	}
	form.SPA = true
	if _, err := renderChange(form, data); err == nil || !strings.Contains(err.Error(), "try_files") {
		t.Fatal("overwrote custom fallback", err)
	}
	if _, err := renderChange(site{Kind: "redirect", Domain: s.Domain, Target: "https://example.org", RedirectCode: 302}, data); err == nil {
		t.Fatal("removed custom location")
	}
	bad := strings.Replace(src, "server_name demo.test;", "server_name second.test;", 1)
	if _, err := renderChange(form, []byte(bad)); err == nil {
		t.Fatal("missing domain guard")
	}
}

func TestNginxGlobalFields(t *testing.T) {
	src := "# old\nworker_processes auto;\nevents { worker_connections 512; }\nhttp {\n    # gzip off;\n    server { gzip on; }\n    include /etc/nginx/conf.d/*.conf;\n    sendfile on; # keep\n}\n"
	changed, fields, err := globalFields(src, map[string]string{"worker_processes": "2", "worker_connections": "1024", "gzip": "off", "sendfile": "", "keepalive_timeout": "20s"})
	if err != nil || fields["gzip"] != "off" {
		t.Fatal(err, fields)
	}
	for _, want := range []string{"worker_processes 2;", "worker_connections 1024;", "server { gzip on; }", "\n    gzip off;", "include /etc/nginx/conf.d/*.conf;", " # keep", "keepalive_timeout 20s;"} {
		if !strings.Contains(changed, want) {
			t.Fatal(want, changed)
		}
	}
	if strings.Contains(changed, "sendfile on;") {
		t.Fatal(changed)
	}
	for _, update := range []map[string]string{{"gzip": "on; #"}, {"sendfile": "unknown"}, {"worker_processes": "-1"}, {"server_tokens": "off;\n}"}, {"not_a_directive": "1"}} {
		if _, _, err := globalFields(src, update); err == nil {
			t.Fatal(update)
		}
	}
	for _, broken := range []string{"http {", "http { # }", "worker_processes 2", "{ }}", "http { include \"; }", "http { a b\\"} {
		if _, err := parseNginx(broken); err == nil {
			t.Fatal(broken)
		}
	}
}

func TestManualUnitsAndIndependentProxyTimeouts(t *testing.T) {
	initial, err := (site{Domain: "demo.test", Kind: "proxy", Proxies: []proxyRule{{Path: "/", Target: "http://localhost", Timeout: 60}}}).render()
	if err != nil {
		t.Fatal(err)
	}
	src := strings.NewReplacer("listen 80;", "listen 80;\n    client_max_body_size 64M;", "proxy_read_timeout 60s;", "proxy_read_timeout 75; # read").Replace(string(initial))
	f, err := parseSiteFile([]byte(src), "demo.test")
	if err != nil {
		t.Fatal(err)
	}
	s, err := f.form()
	if err != nil || s.MaxBodyMB == nil || *s.MaxBodyMB != 64 || s.Proxies[0].ReadTimeout != 75 || s.Proxies[0].SendTimeout != 60 {
		t.Fatal(s, err)
	}
	*s.MaxBodyMB = 16
	s.Proxies[0].ReadTimeout = 77
	data, err := renderChange(s, f.data)
	if err != nil || !strings.Contains(string(data), "client_max_body_size 16m;") || !strings.Contains(string(data), "proxy_read_timeout 77s; # read") || !strings.Contains(string(data), "proxy_send_timeout 60s;") {
		t.Fatal(string(data), err)
	}
}
