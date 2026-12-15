package main

import (
	"archive/zip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
)

func assets() (http.Handler, error) {
	index, err := content.ReadFile("public/index.html")
	if err != nil {
		return nil, err
	}
	// embed.FS files implement ReaderAt. Keep the ZIP in the executable and
	// read only the requested entry, including for the large terminal bundle.
	packed, err := content.Open("public/assets.zip")
	if err != nil {
		return nil, err
	}
	info, err := packed.Stat()
	if err != nil {
		return nil, err
	}
	z, err := zip.NewReader(packed.(io.ReaderAt), info.Size())
	if err != nil {
		return nil, err
	}
	return assetHandler(index, z)
}

func assetHandler(index []byte, z *zip.Reader) (http.Handler, error) {
	files := make(map[string]*zip.File, len(z.File))
	for _, f := range z.File {
		files[f.Name] = f
	}
	if files["app.js"] == nil || files["app.css"] == nil {
		return nil, errors.New("assets.zip 缺少 app.js 或 app.css")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", "no-cache")
		name, ok := strings.CutPrefix(r.URL.Path, "/assets/")
		if !ok {
			h.Set("Content-Type", "text/html; charset=utf-8")
			h.Set("Content-Length", strconv.Itoa(len(index)))
			if r.Method != http.MethodHead {
				_, _ = w.Write(index)
			}
			return
		}
		f := files[name]
		if f == nil {
			http.NotFound(w, r)
			return
		}
		tag := fmt.Sprintf(`W/"%08x-%x"`, f.CRC32, f.UncompressedSize64)
		h.Set("Vary", "Accept-Encoding")
		h.Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		switch path.Ext(name) {
		case ".css":
			h.Set("Content-Type", "text/css; charset=utf-8")
		case ".svg":
			h.Set("Content-Type", "image/svg+xml")
		case ".js":
			h.Set("Content-Type", "text/javascript; charset=utf-8")
		default:
			h.Set("Content-Type", "text/plain; charset=utf-8")
		}
		if f.Method == zip.Deflate && acceptsGzip(r.Header.Get("Accept-Encoding")) {
			serveDeflated(w, r, f)
			return
		}
		body, err := f.Open()
		if err != nil {
			http.Error(w, "asset error", http.StatusInternalServerError)
			return
		}
		defer body.Close()
		h.Set("Content-Length", strconv.FormatUint(f.UncompressedSize64, 10))
		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, body)
		}
	}), nil
}

func acceptsGzip(header string) bool {
	for part := range strings.SplitSeq(header, ",") {
		name, params, hasParams := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		if !hasParams {
			return true
		}
		key, value, _ := strings.Cut(params, "=")
		q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return strings.EqualFold(strings.TrimSpace(key), "q") && err == nil && q > 0 && q <= 1
	}
	return false
}

// Browsers understand gzip as an HTTP content coding. Reuse the ZIP entry's
// DEFLATE bytes verbatim, adding only the RFC 1952 header and trailer.
func serveDeflated(w http.ResponseWriter, r *http.Request, f *zip.File) {
	raw, err := f.OpenRaw()
	if err != nil {
		http.Error(w, "asset error", http.StatusInternalServerError)
		return
	}
	header := []byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 255}
	var trailer [8]byte
	binary.LittleEndian.PutUint32(trailer[:4], f.CRC32)
	binary.LittleEndian.PutUint32(trailer[4:], uint32(f.UncompressedSize64))
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Set("Content-Length", strconv.FormatUint(f.CompressedSize64+uint64(len(header)+len(trailer)), 10))
	if r.Method == http.MethodHead {
		return
	}
	if _, err = w.Write(header); err != nil {
		return
	}
	if _, err = io.Copy(w, raw); err != nil {
		return
	}
	_, _ = w.Write(trailer[:])
}
