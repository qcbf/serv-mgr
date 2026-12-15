//go:build ignore

// Build a local Linux archive with the correct Unix modes even from Windows.
package main

import (
	"archive/zip"
	"crypto/sha256"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func main() {
	check(os.MkdirAll("dist", 0755))
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", "dist/serv-mgr", ".")
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	check(cmd.Run())
	const archive = "dist/serv-mgr-linux-amd64.zip"
	file, err := os.Create(archive)
	check(err)
	h := sha256.New()
	w := zip.NewWriter(io.MultiWriter(file, h))
	for _, path := range []string{"dist/serv-mgr", "deploy/serv-mgr.service", "deploy/nginx-panel.conf.example", "LICENSE", "README.md"} {
		src, err := os.Open(path)
		check(err)
		// Use the same metadata for a given build on every host.
		header := &zip.FileHeader{Name: filepath.Base(path), Method: zip.Deflate, Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)}
		header.SetMode(0644)
		if path == "dist/serv-mgr" {
			header.SetMode(0755)
		}
		entry, err := w.CreateHeader(header)
		check(err)
		_, err = io.Copy(entry, src)
		check(err)
		check(src.Close())
	}
	check(w.Close())
	check(file.Close())
	line := fmt.Sprintf("%x  %s\n", h.Sum(nil), filepath.Base(archive))
	check(os.WriteFile(archive+".sha256", []byte(line), 0644))
	fmt.Print(line)
}
