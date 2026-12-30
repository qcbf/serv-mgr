package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestRoutes(t *testing.T) {
	payload := strings.Repeat("let message = 'hello'\n", 300)
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range []string{"app.js", "app.css"} {
		f, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(f, payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	index, err := content.ReadFile("public/index.html")
	if err != nil {
		t.Fatal(err)
	}
	frontend, err := assetHandler(index, reader)
	if err != nil {
		t.Fatal(err)
	}
	h := routes(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, payload)
	}), frontend)
	request := func(method, path, encoding, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Accept-Encoding", encoding)
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Header().Get("Content-Security-Policy") == "" {
			t.Error("missing CSP")
		}
		return w
	}
	get := func(path string) *httptest.ResponseRecorder {
		return request("GET", path, "br, gzip, deflate", "")
	}
	if w := get("/system/files?path=/tmp"); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("/assets/app.js")) {
		t.Fatal("direct link failed")
	}
	if w := get("/assets/unknown.js"); w.Code != 404 {
		t.Fatal("unknown asset returned HTML")
	}
	if w := get("/api/monitor/now"); w.Body.String() != payload {
		t.Fatal("live data changed")
	}
	if w := get("/webdav/"); w.Body.String() != payload {
		t.Fatal("WebDAV route was not sent to the API handler")
	}
	w := get("/assets/app.js")
	if w.Header().Get("Content-Encoding") != "gzip" || w.Body.Len() >= len(payload) {
		t.Fatal("failed to serve the compressed ZIP entry")
	}
	if w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatal("invalid asset headers")
	}
	tag := w.Header().Get("ETag")
	if tag == "" || request("GET", "/assets/app.js", "gzip", tag).Code != http.StatusNotModified {
		t.Fatal("asset cache revalidation failed")
	}
	head := request("HEAD", "/assets/app.js", "gzip", "")
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != w.Header().Get("Content-Length") {
		t.Fatal("invalid HEAD response")
	}
	g, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	data, err := io.ReadAll(g)
	if err != nil || string(data) != payload {
		t.Fatal("corrupt HTTP response")
	}
	for _, encoding := range []string{"", "gzip;q=0, identity", "br", "notgzip"} {
		plain := request("GET", "/assets/app.js", encoding, "")
		if plain.Body.String() != payload || plain.Header().Get("Content-Encoding") != "" {
			t.Fatalf("uncompressed fallback failed for %q", encoding)
		}
	}
}
