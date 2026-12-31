package panel

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"

	"golang.org/x/net/webdav"
)

func webDAVPublicURL(user *webDAVAccount) string {
	return webDAVPublicPath + "/" + url.PathEscape(user.username) + "/"
}

func webDAVPublicRequest(r *http.Request) (string, string, bool) {
	suffix, ok := strings.CutPrefix(r.URL.EscapedPath(), webDAVPublicPath+"/")
	if !ok {
		return "", "", false
	}
	segment, rest, _ := strings.Cut(suffix, "/")
	if segment == "" {
		return "", "", false
	}
	username, err := url.PathUnescape(segment)
	if err != nil || !validWebDAVUser(username) {
		return "", "", false
	}
	relative, err := url.PathUnescape(rest)
	if err != nil {
		return "", "", false
	}
	relative, ok = webDAVName(relative)
	return username, relative, ok
}

func (a *App) serveWebDAVPublic(w http.ResponseWriter, r *http.Request) bool {
	username, relative, ok := webDAVPublicRequest(r)
	if !ok {
		return false
	}
	a.mu.Lock()
	user := a.webdavUsersByName[username]
	a.mu.Unlock()
	if user == nil || (!user.httpDownload && !user.httpPreview) {
		// With no active public link, let DAV authenticate reads of ordinary
		// files in a mounted folder named "public".
		if r.Header.Get("Authorization") != "" {
			return false
		}
		http.NotFound(w, r)
		return true
	}
	f, err := (webDAVFileSystem{path: user.path}).OpenFile(r.Context(), relative, os.O_RDONLY, 0)
	if err != nil {
		http.NotFound(w, r)
		return true
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return true
	}
	if info.IsDir() {
		if !user.httpPreview {
			http.NotFound(w, r)
			return true
		}
		serveWebDAVDirectory(w, r, f, user, relative)
		return true
	}
	if !user.httpDownload {
		http.NotFound(w, r)
		return true
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
	return true
}

func serveWebDAVDirectory(w http.ResponseWriter, r *http.Request, f webdav.File, user *webDAVAccount, relative string) {
	if !strings.HasSuffix(r.URL.EscapedPath(), "/") {
		target := r.URL.EscapedPath() + "/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}
	entries, err := f.Readdir(-1)
	if err != nil {
		http.Error(w, "无法读取目录", http.StatusInternalServerError)
		return
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir() != entries[j].IsDir() {
			return entries[i].IsDir()
		}
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
	var body strings.Builder
	title := user.username
	if relative != "." {
		title += "/" + relative
	}
	fmt.Fprintf(&body, directoryHeader, html.EscapeString(title))
	if relative != "." {
		body.WriteString(`<li><a href="../">上一级目录</a></li>`)
	}
	for _, entry := range entries {
		label := html.EscapeString(entry.Name())
		body.WriteString("<li>")
		if entry.IsDir() || user.httpDownload {
			href := "./" + url.PathEscape(entry.Name())
			if entry.IsDir() {
				href += "/"
				label += "/"
			}
			fmt.Fprintf(&body, `<a href="%s">%s</a>`, html.EscapeString(href), label)
		} else {
			body.WriteString(label)
		}
		if !entry.IsDir() {
			fmt.Fprintf(&body, "<small>%d B</small>", entry.Size())
		}
		body.WriteString("</li>")
	}
	body.WriteString("</ul></main></body></html>")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	content := body.String()
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(content)))
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, content)
	}
}

const directoryHeader = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>%[1]s</title>
<style>
body{font:14px/1.5 system-ui,sans-serif;color:#233c33;background:#eaf0e5;margin:16px}
main{max-width:54rem;margin:auto;background:#fffef7;border:1px solid #cddbcf;border-radius:6px;overflow-wrap:anywhere}
h1{font-size:16px;margin:0;background:#dbeadc;padding:9px 12px}
ul{list-style:none;padding:0;margin:0}
li{display:flex;justify-content:space-between;gap:8px;padding:6px 12px;border-top:1px solid #e1e7da}
li:hover{background:#f1f5eb}a{color:#15674e;text-decoration:none}a:hover{text-decoration:underline}small{color:#586e61;white-space:nowrap}
</style></head><body><main><h1>%[1]s</h1><ul>`
