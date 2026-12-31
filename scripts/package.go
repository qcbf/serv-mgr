// Build a local Linux archive with the correct Unix modes even from Windows.
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func buildVersion(previous, override string) (string, error) {
	v := strings.TrimSpace(previous)
	if override != "" {
		v = strings.TrimPrefix(override, "v")
	}
	parts := versionPattern.FindStringSubmatch(v)
	if parts == nil || len(v) > 64 {
		return "", fmt.Errorf("版本号 %q 无效，请使用 1.0.0 格式", v)
	}
	if override != "" {
		return v, nil
	}
	patch, err := strconv.ParseUint(parts[3], 10, 64)
	if err != nil || patch == ^uint64(0) {
		return "", fmt.Errorf("版本号 %q 的末位无法递增", v)
	}
	return fmt.Sprintf("%s.%s.%d", parts[1], parts[2], patch+1), nil
}

func main() {
	check(os.MkdirAll("dist", 0755))
	check(build())
}

func build() error {
	// Serialize concurrent builds and publish the new version only after the ZIP and both checksums.
	pending, err := os.OpenFile("VERSION.tmp", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return fmt.Errorf("无法创建 VERSION.tmp，请检查是否有其他打包任务：%w", err)
	}
	defer os.Remove(pending.Name())
	defer pending.Close()
	previous, err := os.ReadFile("VERSION")
	if err != nil {
		return err
	}
	version, err := buildVersion(string(previous), os.Getenv("SERV_MGR_VERSION"))
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(pending, version); err != nil {
		return err
	}
	if err := pending.Close(); err != nil {
		return err
	}
	fmt.Println("ServMgr", version)
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w -X main.version="+version, "-o", "dist/serv-mgr", ".")
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	if err := writeArchive(); err != nil {
		return err
	}
	return os.Rename(pending.Name(), "VERSION")
}

func writeArchive() error {
	const archive = "dist/serv-mgr-linux-amd64.zip"
	const program = "dist/serv-mgr"
	const screenshotDir = "docs/screenshots/"
	screenshots, err := filepath.Glob(screenshotDir + "*.png")
	if err != nil {
		return err
	}
	file, err := os.Create(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	archiveHash, programHash := sha256.New(), sha256.New()
	w := zip.NewWriter(io.MultiWriter(file, archiveHash))
	files := []string{program, "deploy/serv-mgr.service", "deploy/nginx-panel.conf.example", "LICENSE", "README.md"}
	for _, path := range append(files, screenshots...) {
		src, err := os.Open(path)
		if err != nil {
			return err
		}
		// Use the same metadata for a given build on every host.
		header := &zip.FileHeader{Name: filepath.Base(path), Method: zip.Deflate, Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)}
		header.SetMode(0644)
		if path == program {
			header.SetMode(0755)
		}
		entry, err := w.CreateHeader(header)
		if err == nil {
			if path == "README.md" {
				var readme []byte
				readme, err = io.ReadAll(src)
				if err == nil {
					// The updater accepts only root-level files, so ZIP image links use basenames.
					readme = bytes.ReplaceAll(readme, []byte("]("+screenshotDir), []byte("]("))
					readme = bytes.ReplaceAll(readme, []byte(`src="`+screenshotDir), []byte(`src="`))
					_, err = entry.Write(readme)
				}
			} else {
				if path == program {
					entry = io.MultiWriter(entry, programHash)
				}
				_, err = io.Copy(entry, src)
			}
		}
		closeErr := src.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := writeChecksum(program, programHash.Sum(nil)); err != nil {
		return err
	}
	return writeChecksum(archive, archiveHash.Sum(nil))
}

func writeChecksum(path string, sum []byte) error {
	line := fmt.Sprintf("%x  %s\n", sum, filepath.Base(path))
	if err := os.WriteFile(path+".sha256", []byte(line), 0644); err != nil {
		return err
	}
	fmt.Print(line)
	return nil
}
