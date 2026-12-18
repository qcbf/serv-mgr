package system

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"serv-mgr/internal/httpx"
)

const (
	maxText  = 128 << 10
	pageSize = 160
)

func validPath(p string) bool {
	if len(p) > 4095 || !path.IsAbs(p) || p != path.Clean(p) || !utf8.ValidString(p) || strings.IndexFunc(p, unicode.IsControl) >= 0 {
		return false
	}
	switch strings.SplitN(p[1:], "/", 2)[0] {
	case "proc", "sys", "dev", "run":
		return false
	}
	return true
}

func protected(p string) bool {
	switch p {
	case "/", "/etc/passwd", "/etc/shadow", "/etc/gshadow", "/etc/group", "/etc/fstab",
		"/etc/ssh/sshd_config", "/etc/sudoers", swapPath:
		return true
	}
	return strings.HasPrefix(p, "/etc/ssh/sshd_config.d/") || strings.HasPrefix(p, "/etc/sudoers.d/") ||
		strings.HasSuffix(p, "/.ssh/authorized_keys")
}

func fileParent(p string) (*os.Root, string, error) {
	if !validPath(p) || p == "/" {
		return nil, "", errors.New("请使用规范的绝对路径，不能访问设备和虚拟目录")
	}
	dir, err := openFolder(path.Dir(p))
	return dir, path.Base(p), err
}

func revision(info os.FileInfo) string {
	return fmt.Sprintf("%d-%d-%o-%s", info.Size(), info.ModTime().UnixNano(), info.Mode(), owner(info))
}

func directory(r *http.Request) (data, error) {
	q := r.URL.Query()
	p := q.Get("path")
	if p == "" {
		p = "/"
	}
	if !validPath(p) {
		return nil, errors.New("不支持此路径，请使用绝对路径并避开虚拟目录")
	}
	pg, err := strconv.Atoi(q.Get("page"))
	if err != nil || pg < 1 || pg > 10000 {
		pg = 1
	}
	d, err := openFolder(p)
	if err != nil {
		return nil, fmt.Errorf("无法打开目录 %s（不跟随符号链接） %w", p, err)
	}
	defer d.Close()
	f, err := d.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()

	// Bounded pages even when the directory contains millions of files.
	skip := (pg - 1) * pageSize
	entries := make([]data, 0, pageSize)
	more := false
	search := strings.ToLower(q.Get("q"))
	for {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		names, err := f.Readdirnames(256)
		if err != nil && err != io.EOF {
			return nil, err
		}
		for _, name := range names {
			if !strings.Contains(strings.ToLower(name), search) {
				continue
			}
			if skip > 0 {
				skip--
				continue
			}
			if len(entries) == pageSize {
				more = true
				break
			}
			i, err := d.Lstat(name)
			if err != nil {
				continue
			}
			kind := "special"
			full := path.Join(p, name)
			if validPath(full) {
				switch {
				case i.IsDir():
					kind = "dir"
				case i.Mode().IsRegular():
					kind = "file"
				case i.Mode()&os.ModeSymlink != 0:
					kind = "link"
				}
			}
			entries = append(entries, data{
				"name": name, "kind": kind, "size": i.Size(), "owner": owner(i), "mode": i.Mode().String(),
				"perm":     fmt.Sprintf("%03o", i.Mode().Perm()),
				"modified": i.ModTime().Unix(), "version": revision(i), "protected": protected(full),
			})
		}
		if more || err == io.EOF {
			break
		}
	}
	slices.SortFunc(entries, func(a, b data) int {
		if a["kind"] == "dir" && b["kind"] != "dir" {
			return -1
		}
		if b["kind"] == "dir" && a["kind"] != "dir" {
			return 1
		}
		return strings.Compare(a["name"].(string), b["name"].(string))
	})
	return data{"path": p, "entries": entries, "page": pg, "more": more}, nil
}

func openRegular(dir *os.Root, name string) (*os.File, os.FileInfo, error) {
	before, err := dir.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, errors.New("只可读取普通文件")
	}
	f, err := dir.OpenFile(name, readFlags, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, before) || !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, errors.New("文件已改变，请刷新")
	}
	return f, info, nil
}

func readText(f *os.File) (string, error) {
	b, err := io.ReadAll(io.LimitReader(f, maxText+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxText || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", errors.New("在线编辑仅支持不超过 128 KiB 的 UTF-8 文本，请下载或在终端查看")
	}
	return string(b), nil
}

func loadText(p string) (string, error) {
	d, name, err := fileParent(p)
	if err != nil {
		return "", err
	}
	defer d.Close()
	f, _, err := openRegular(d, name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return readText(f)
}

func digest(b string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(b))) }

func textFile(r *http.Request) (data, error) {
	p := r.URL.Query().Get("path")
	content, err := loadText(p)
	if err != nil {
		return nil, err
	}
	return data{"content": content, "version": digest(content), "protected": protected(p)}, nil
}

func download(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	d, name, err := fileParent(p)
	if err != nil {
		httpx.Error(w, 400, err.Error())
		return
	}
	defer d.Close()
	f, info, err := openRegular(d, name)
	if err != nil {
		httpx.Error(w, 400, err.Error())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	http.ServeContent(w, r, name, info.ModTime(), f)
}

// Large files stream straight to the temporary file. Apply an idle deadline
// instead of timing out a transfer that is still making progress.
type uploadReader struct {
	io.Reader
	conn  *http.ResponseController
	renew time.Time
}

func (u *uploadReader) Read(dst []byte) (int, error) {
	if now := time.Now(); now.After(u.renew) {
		_ = u.conn.SetReadDeadline(now.Add(3 * time.Minute))
		_ = u.conn.SetWriteDeadline(now.Add(4 * time.Minute))
		u.renew = now.Add(time.Minute)
	}
	return u.Reader.Read(dst)
}

func fileMode(s string) (os.FileMode, error) {
	if s == "" {
		return 0600, nil
	}
	n, err := strconv.ParseUint(s, 8, 9)
	if err != nil || len(s) != 3 {
		return 0, errors.New("请输入三位权限数字，例如 644")
	}
	return os.FileMode(n), nil
}

var errUploadConflict = errors.New("上传目标已存在或有变化，请重新上传并确认覆盖")

func openUploadTarget(p string) (*os.Root, string, os.FileInfo, error) {
	if protected(p) {
		return nil, "", nil, errors.New("此路径受到保护，请选择其他上传目标")
	}
	d, name, err := fileParent(p)
	if err != nil {
		return nil, "", nil, err
	}
	target, err := d.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return d, name, nil, nil
	}
	if err == nil && !target.Mode().IsRegular() {
		err = errors.New("上传覆盖仅支持普通文件")
	}
	if err != nil {
		d.Close()
		return nil, "", nil, err
	}
	return d, name, target, nil
}

func checkUpload(r *http.Request) (data, error) {
	d, _, target, err := openUploadTarget(r.URL.Query().Get("path"))
	if err != nil {
		return nil, err
	}
	defer d.Close()
	result := data{}
	if target != nil {
		result["overwrite"] = revision(target)
	}
	return result, nil
}

func upload(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	if q.Get("confirm") != "1" {
		return errors.New("请确认上传目标路径")
	}
	mode, err := fileMode(q.Get("mode"))
	if err != nil {
		return err
	}
	p := q.Get("path")
	d, name, target, err := openUploadTarget(p)
	if err != nil {
		return err
	}
	defer d.Close()
	overwrite := q.Get("overwrite")
	if (target == nil && overwrite != "") || (target != nil && overwrite != revision(target)) {
		return errUploadConflict
	}
	if space, err := availableBytes(path.Dir(p)); err == nil && r.ContentLength > space {
		return errors.New("磁盘剩余空间不足")
	}
	src := &uploadReader{Reader: r.Body, conn: http.NewResponseController(w)}
	err = commitFile(d, name, src, fileWriteOptions{mode: mode, uploadTarget: target})
	if errors.Is(err, os.ErrExist) || (target != nil && errors.Is(err, os.ErrNotExist)) {
		return errUploadConflict
	}
	return err
}

type fileWriteOptions struct {
	mode         os.FileMode // permissions for a newly created file
	version      string      // expected content digest when saving an edit
	uploadTarget os.FileInfo // existing file found before receiving an upload
}

// Publish only after a complete write. Link fails if a new file's name is taken.
func commitFile(d *os.Root, name string, src io.Reader, options fileWriteOptions) error {
	tmp := ".serv-mgr-" + rand.Text()
	f, err := d.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer d.Remove(tmp)
	defer f.Close()
	if _, err := io.Copy(f, src); err != nil {
		return err
	}
	var target os.FileInfo
	if options.version != "" || options.uploadTarget != nil {
		old, info, err := openRegular(d, name)
		if err != nil {
			return err
		}
		defer old.Close()
		if expected := options.uploadTarget; expected != nil && (!os.SameFile(info, expected) || revision(info) != revision(expected)) {
			return errUploadConflict
		}
		if options.version != "" {
			initial, err := readText(old)
			if err != nil {
				return err
			}
			if digest(initial) != options.version {
				return errors.New("内容已在别处更改，请刷新后再编辑")
			}
		}
		if err := keepPermissions(f, info, old); err != nil {
			return err
		}
		target = info
	} else if err := f.Chmod(options.mode); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if target == nil {
		return d.Link(tmp, name)
	}
	current, err := d.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(current, target) || revision(current) != revision(target) {
		if options.uploadTarget != nil {
			return errUploadConflict
		}
		return errors.New("目标文件已改变，请刷新后重试")
	}
	return d.Rename(tmp, name)
}

func storeText(p, content, version string, mode os.FileMode) error {
	if len(content) > maxText || !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return errors.New("仅支持 128 KiB 以内的 UTF-8 文本")
	}
	d, name, err := fileParent(p)
	if err != nil {
		return err
	}
	defer d.Close()
	return commitFile(d, name, strings.NewReader(content), fileWriteOptions{mode: mode, version: version})
}

// ReadConfigText and UpdateConfigText share the file editor's no-symlink,
// revision and permission checks with service-specific config editors.
func ReadConfigText(path string) (string, error) { return loadText(path) }
func UpdateConfigText(path, before, after string) error {
	return storeText(path, after, digest(before), 0600)
}

func changeFile(_ context.Context, c change) error {
	if protected(c.Path) && !(c.Action == "save" && c.EditSystem && c.Version != "" && c.Path != swapPath) {
		return errors.New("请在编辑器中选择编辑系统文件")
	}
	if c.Action == "save" {
		mode, err := fileMode(c.Mode)
		if err != nil {
			return err
		}
		return storeText(c.Path, c.Value, c.Version, mode)
	}
	d, name, err := fileParent(c.Path)
	if err != nil {
		return err
	}
	defer d.Close()
	switch c.Action {
	case "mkdir":
		return d.Mkdir(name, 0755)
	case "remove", "rename", "chmod":
		info, err := d.Lstat(name)
		if err != nil {
			return err
		}
		if (!info.Mode().IsRegular() && !info.IsDir()) || revision(info) != c.Version {
			return errors.New("目标已更改或类型不支持，请刷新后重试")
		}
		if c.Action == "rename" {
			newPath := path.Join(path.Dir(c.Path), c.Name)
			if c.Name == "" || c.Name == "." || c.Name == ".." || strings.Contains(c.Name, "/") || !validPath(newPath) || protected(newPath) {
				return errors.New("请填写有效的新名称")
			}
			return renameWithin(d, name, c.Name)
		}
		if c.Action == "chmod" {
			mode, err := fileMode(c.Value)
			if err != nil || c.Value == "" {
				return errors.New("请输入 000 到 777 之间的三位八进制权限")
			}
			return setPermissions(d, name, info, mode)
		}
		return d.Remove(name) // never remove a non-empty directory
	default:
		return errAction
	}
}
