package services

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"serv-mgr/internal/httpx"
)

// The first line belongs to the panel. It is the last form snapshot, even
// when the rest of the configuration has been edited directly.
type siteFile struct {
	site
	data, generated []byte
}

func (f siteFile) custom() bool       { return !bytes.Equal(f.data, f.generated) }
func siteRevision(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func configBody(data []byte) string {
	_, body, _ := bytes.Cut(data, []byte("\n"))
	return string(body)
}

func readSiteFile(name, domain string) (siteFile, error) {
	var f siteFile
	fi, err := os.Lstat(name)
	if err != nil {
		return f, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxConfigSize {
		return f, errors.New("网站配置并非普通文件或超过 128 KiB")
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return f, err
	}
	return parseSiteFile(data, domain)
}

func parseSiteFile(data []byte, domain string) (siteFile, error) {
	var f siteFile
	if len(data) > maxConfigSize {
		return f, errors.New("网站配置超过 128 KiB")
	}
	header, _, ok := bytes.Cut(data, []byte("\n"))
	if !ok || !bytes.HasPrefix(header, []byte(marker)) || json.Unmarshal(header[len(marker):], &f.site) != nil || f.Domain != domain {
		return siteFile{}, errors.New("无法确认网站配置归属")
	}
	var err error
	f.generated, err = f.render()
	if err != nil || !bytes.HasPrefix(f.generated, data[:len(header)+1]) {
		return siteFile{}, errors.New("网站配置首行已损坏，请先恢复面板标记")
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return siteFile{}, errors.New("网站配置必须是 UTF-8 文本")
	}
	f.data = data
	return f, nil
}

var errSiteChanged = errors.New("网站配置已变化，请刷新后重试")

// Every write, including certificate binding, goes through renderChange.
func readSite(name, domain string) (site, []byte, error) {
	f, err := readSiteFile(name, domain)
	if err != nil {
		return site{}, nil, err
	}
	s, err := f.form()
	return s, f.data, err
}

func configEditor(w http.ResponseWriter, r *http.Request) {
	domain := r.URL.Query().Get("domain")
	if !validDomain(domain) {
		httpx.Error(w, 400, "域名无效")
		return
	}
	f, err := readSiteFile(configPath(domain), domain)
	if err != nil {
		httpx.Error(w, 400, err.Error())
		return
	}
	httpx.JSON(w, map[string]any{
		"path": configPath(domain), "revision": siteRevision(f.data),
		"content": configBody(f.data), "generated": configBody(f.generated),
	})
}

func (f siteFile) edited(content, revision string) ([]byte, error) {
	if revision != siteRevision(f.data) {
		return nil, errSiteChanged
	}
	if strings.TrimSpace(content) == "" || strings.ContainsRune(content, 0) || !utf8.ValidString(content) {
		return nil, errors.New("请输入有效的 Nginx 配置")
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	header, _, _ := bytes.Cut(f.data, []byte("\n"))
	if len(header)+1+len(content) > maxConfigSize {
		return nil, errors.New("网站配置超过 128 KiB")
	}
	return []byte(string(header) + "\n" + content), nil
}

func (a siteInput) updateFile(ctx context.Context) error {
	name := configPath(a.Domain)
	f, err := readSiteFile(name, a.Domain)
	if err != nil {
		return err
	}
	if a.Op == "delete" {
		if (f.custom() || a.Revision != "") && a.Revision != siteRevision(f.data) {
			return errSiteChanged
		}
		return changeSite(ctx, f.site, f.data, true)
	}
	next, err := f.edited(a.Content, a.Revision)
	if err != nil {
		return err
	}
	return commitConfig(name, f.data, next, func() error { return checkAndReload(ctx, a.Domain) })
}
