package services

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Identify the content server independently of the optional HTTP redirect.
// A TLS transition can then keep existing locations on the content server.
func siteTree(body string, s site) (*directive, *directive, error) {
	root, err := parseNginx(body)
	if err != nil {
		return nil, nil, err
	}
	var main *directive
	for _, d := range root.children {
		if d.key() != "server" || !d.block {
			continue
		}
		if !slices.Contains(strings.Fields(d.value("server_name")), s.Domain) {
			continue
		}
		ssl := false
		for _, child := range d.children {
			if child.words[0] == "listen" && slices.Contains(child.words, "ssl") {
				ssl = true
			}
		}
		if ssl != s.HTTPS {
			if !s.HTTPS {
				return nil, nil, errors.New("配置中已有手写 HTTPS 服务，请先核对证书与监听设置")
			}
			d.role = "HTTP 跳转"
			continue
		}
		if main != nil {
			return nil, nil, errors.New("同一域名匹配多个 server，无法确定要编辑的站点")
		}
		main = d
		main.role = "网站服务"
	}
	if main == nil {
		return nil, nil, errors.New("未找到匹配域名和协议的 server，请在配置文件中核对 server_name 和 listen")
	}
	return root, main, nil
}

func numberWithUnit(v, unit string, limit int) (int, bool) {
	raw, ok := strings.CutSuffix(v, unit)
	if !ok && unit != "s" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > limit || strconv.Itoa(n) != raw {
		return 0, false
	}
	return n, true
}

func bodyLimit(v string) (int, bool) {
	if v == "0" {
		return 0, true
	}
	return numberWithUnit(strings.ToLower(v), "m", 1048576)
}

func sameSetting(old, got *directive) bool {
	if old.raw == got.raw {
		return true
	}
	if old.block || got.block || strings.Contains(got.raw, "#") {
		return false
	}
	if slices.Equal(old.words, got.words) {
		return true
	}
	if len(old.words) != 2 || len(got.words) != 2 {
		return false
	}
	switch old.words[0] {
	case "client_max_body_size":
		n, ok := bodyLimit(got.words[1])
		return ok && old.words[1] == strconv.Itoa(n)+"m"
	case "keepalive_timeout", "client_body_timeout", "proxy_connect_timeout", "proxy_read_timeout", "proxy_send_timeout":
		n, ok := numberWithUnit(got.words[1], "s", 86400)
		return ok && old.words[1] == strconv.Itoa(n)+"s"
	}
	return false
}

// Import representable edits for the form. Unrecognized values remain in the
// source and the merge below refuses to overwrite them with stale metadata.
func (f siteFile) form() (site, error) {
	s := f.site
	if !f.custom() {
		return s, nil
	}
	_, d, err := siteTree(configBody(f.data), s)
	if err != nil {
		return s, err
	}
	if v := d.value("client_max_body_size"); v == "" {
		s.MaxBodyMB = nil
	} else if n, ok := bodyLimit(v); ok {
		s.MaxBodyMB = &n
	}
	if v := d.value("keepalive_timeout"); v == "" {
		s.Keepalive = nil
	} else if n, ok := numberWithUnit(v, "s", 86400); ok {
		s.Keepalive = &n
	}
	s.BodyTimeout, _ = numberWithUnit(d.value("client_body_timeout"), "s", 86400)
	s.Gzip = d.value("gzip") == "on"
	s.GzipOff = d.value("gzip") == "off"
	s.NoAccessLog = d.value("access_log") == "off"
	s.HideVersion = d.value("server_tokens") == "off"
	s.IPv6 = d.value("listen IPv6") != ""
	loc, _ := d.find("location /")
	if s.Kind == "static" {
		if v := d.value("root"); staticRoot.MatchString(v) && len(v) <= 4095 {
			s.Target = v
		}
		v := d.value("index")
		if v != "" && v != "index.html index.htm" && len(v) <= 512 && !slices.ContainsFunc(strings.Fields(v), func(x string) bool { return !indexFile.MatchString(x) }) {
			s.Index = v
		}
		s.AutoIndex = d.value("autoindex") == "on"
		s.CacheMinutes, _ = numberWithUnit(loc.value("expires"), "m", 525600)
		if v := loc.value("try_files"); v == "$uri $uri/ =404" {
			s.SPA = false
		} else if strings.HasPrefix(v, "$uri $uri/ /") {
			s.SPA = true
		}
	} else if s.Kind == "redirect" {
		a := strings.Fields(loc.value("return"))
		if len(a) == 2 {
			candidate := s
			candidate.RedirectCode, _ = strconv.Atoi(a[0])
			candidate.Target, candidate.KeepURI = strings.CutSuffix(a[1], "$request_uri")
			if candidate.validate() == nil {
				s = candidate
			}
		}
	}
	rules := slices.Clone(s.proxyRules())
	for i, p := range rules {
		key := "location "
		if s.Kind == "static" {
			key += "^~ "
		}
		target, _ := d.find(key + p.Path)
		if target == nil {
			continue
		}
		v := target.value("proxy_pass")
		if u, e := httpTarget(v); e == nil {
			p.StripPrefix = u.Path == "/"
			p.Target = v
			if p.StripPrefix {
				p.Target = strings.TrimSuffix(v, "/")
			}
		}
		if host := target.value("proxy_set_header host"); host != "" {
			p.Host = host
		}
		p.Timeout = 0
		p.ReadTimeout, _ = numberWithUnit(target.value("proxy_read_timeout"), "s", 86400)
		p.SendTimeout, _ = numberWithUnit(target.value("proxy_send_timeout"), "s", 86400)
		p.ConnectTimeout, _ = numberWithUnit(target.value("proxy_connect_timeout"), "s", 86400)
		p.NoBuffer = target.value("proxy_buffering") == "off"
		p.NoRequestBuffer = target.value("proxy_request_buffering") == "off"
		p.NoWebSocket = target.value("proxy_set_header upgrade") == ""
		if p.validate() == nil {
			rules[i] = p
		}
	}
	if len(rules) > 0 {
		s.Proxies = rules
		if s.Kind == "proxy" {
			s.Target = ""
		}
	}
	return s, nil
}

// Three-way merge of the old form, the new form and the actual document.
// Walk only changed keys. Never remove a customized block, even if valid.
func mergeDirectives(src string, base, next, current *directive, depth int, changes *[]textChange) error {
	var keys []string
	for _, d := range base.children {
		keys = append(keys, d.key())
	}
	for _, d := range next.children {
		if !slices.Contains(keys, d.key()) {
			keys = append(keys, d.key())
		}
	}
	for _, key := range keys {
		old, err := base.find(key)
		if err != nil {
			return err
		}
		want, err := next.find(key)
		if err != nil {
			return err
		}
		if old != nil && want != nil && old.raw == want.raw {
			continue
		}
		got, err := current.find(key)
		if err != nil {
			return err
		}
		if got != nil && want != nil && got.raw == want.raw {
			continue
		}
		if got == nil && want == nil {
			continue
		}
		if old != nil && want != nil && got != nil && old.block && want.block && got.block {
			if err := mergeDirectives(src, old, want, got, depth+1, changes); err != nil {
				return err
			}
			continue
		}
		if old == nil && got == nil {
			*changes = append(*changes, insertion(src, current, want.raw, depth))
			continue
		}
		if old == nil || got == nil || !sameSetting(old, got) {
			return fmt.Errorf("手写配置与本次修改冲突（%s），原文已保留，请在配置文件中核对该项", key)
		}
		replacement := ""
		if want != nil {
			replacement = want.raw
		}
		*changes = append(*changes, textChange{got.start, got.end, replacement})
	}
	return nil
}

func renderChange(next site, old []byte) ([]byte, error) {
	after, err := next.render()
	if err != nil || old == nil {
		return after, err
	}
	f, err := parseSiteFile(old, next.Domain)
	if err != nil {
		return nil, err
	}
	if !f.custom() {
		return after, nil
	}
	before, err := f.form()
	if err != nil {
		return nil, err
	}
	baseline, err := before.render()
	if err != nil {
		return nil, err
	}
	base, _, err := siteTree(configBody(baseline), before)
	if err != nil {
		return nil, err
	}
	want, _, err := siteTree(configBody(after), next)
	if err != nil {
		return nil, err
	}
	src := configBody(old)
	current, _, err := siteTree(src, before)
	if err != nil {
		return nil, err
	}
	var changes []textChange
	if err := mergeDirectives(src, base, want, current, 0, &changes); err != nil {
		return nil, err
	}
	body, err := applyText(src, changes)
	if err != nil {
		return nil, err
	}
	header, _, _ := bytes.Cut(after, []byte("\n"))
	if len(header)+len(body)+1 > maxConfigSize {
		return nil, errors.New("合并后配置超过 128 KiB")
	}
	return []byte(string(header) + "\n" + body), nil
}
