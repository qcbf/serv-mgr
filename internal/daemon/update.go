package daemon

import (
	"archive/zip"
	"context"
	"debug/buildinfo"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"serv-mgr/internal/httpx"
)

const (
	maxArchive = 32 << 20
	maxProgram = 64 << 20
)

var errPackage = errors.New("更新包无效")

func (m *Manager) registerUpdate(mux *http.ServeMux, version string) {
	mux.HandleFunc("GET /api/update", func(w http.ResponseWriter, r *http.Request) {
		httpx.JSON(w, map[string]any{
			"version": version, "platform": runtime.GOOS + "/" + runtime.GOARCH,
			"executable": m.exe, "maxBytes": maxArchive, "supported": runtime.GOOS == "linux",
		})
	})
	mux.HandleFunc("POST /api/update", m.update)
}

func (m *Manager) update(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("confirm") != "1" {
		httpx.Error(w, 400, "请确认更新面板")
		return
	}
	if runtime.GOOS != "linux" {
		httpx.Error(w, 409, "本地更新仅支持 Linux")
		return
	}
	if !m.beginChange(w) {
		return
	}
	defer m.mu.Unlock()
	running, err := os.Stat("/proc/self/exe")
	if err != nil {
		httpx.Error(w, 409, "无法读取运行中的程序，请检查 /proc 挂载。"+err.Error())
		return
	}
	if m.exe == "" {
		httpx.Error(w, 409, "无法确认启动时的可执行文件路径，请使用固定路径启动面板")
		return
	}
	if r.ContentLength > maxArchive {
		updateError(w, &http.MaxBytesError{Limit: maxArchive})
		return
	}
	body := http.MaxBytesReader(w, r.Body, maxArchive)
	if err := installUpdate(r.Context(), m.exe, running, body); err != nil {
		updateError(w, err)
		return
	}
	w.Header().Set("Connection", "close")
	httpx.JSON(w, map[string]bool{"restarting": true})
	_ = http.NewResponseController(w).Flush()
	close(m.updated)
}

func updateError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	status, msg := 500, err.Error()
	switch {
	case errors.As(err, &tooLarge):
		status, msg = 413, fmt.Sprintf("ZIP 更新包不能超过 %d MiB", maxArchive>>20)
	case errors.Is(err, errPackage):
		status = 400
	case errors.Is(err, context.Canceled), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, os.ErrDeadlineExceeded):
		status, msg = 408, "上传中断或超时，请检查网络和反向代理的超时设置。"+msg
	case errors.Is(err, syscall.EBUSY):
		status, msg = 409, "程序文件被占用。使用 Docker 时请挂载整个程序目录。"+msg
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		status, msg = 507, "程序目录空间不足或超出磁盘配额。"+msg
	case errors.Is(err, syscall.EROFS), errors.Is(err, os.ErrPermission):
		msg = "请检查程序目录的写入权限和只读挂载设置。" + msg
	}
	httpx.Error(w, status, msg)
}

// Only the fixed executable path is ever published, regardless of the names in the ZIP.
func installUpdate(ctx context.Context, exe string, running os.FileInfo, body io.Reader) error {
	archive, err := os.CreateTemp(filepath.Dir(exe), ".serv-mgr-upload-*")
	if err != nil {
		return fmt.Errorf("创建更新包临时文件失败：%w", err)
	}
	// Unlink the open ZIP on Linux so even an interrupted process leaves no upload behind.
	if err := os.Remove(archive.Name()); err != nil {
		defer os.Remove(archive.Name())
	}
	defer archive.Close()
	size, err := io.Copy(archive, body)
	if err != nil {
		return fmt.Errorf("接收更新包失败（已写入 %d 字节）：%w", size, err)
	}
	entry, err := programEntry(archive, size)
	if err != nil {
		return err
	}
	src, err := entry.Open()
	if err != nil {
		return fmt.Errorf("%w，无法打开 serv-mgr（ZIP 压缩方法 %d）：%v", errPackage, entry.Method, err)
	}
	defer src.Close()
	next, err := os.CreateTemp(filepath.Dir(exe), ".serv-mgr-next-*")
	if err != nil {
		return fmt.Errorf("创建新程序临时文件失败：%w", err)
	}
	defer os.Remove(next.Name())
	err = stageProgram(next, src, entry.UncompressedSize64, running.Mode().Perm())
	closeErr := next.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return fmt.Errorf("关闭新程序文件失败：%w", closeErr)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// An external upgrade may have replaced the path during the upload.
	current, err := os.Lstat(exe)
	if err != nil {
		return fmt.Errorf("检查原程序失败：%w", err)
	}
	if !current.Mode().IsRegular() || !os.SameFile(current, running) {
		return fmt.Errorf("运行中的程序与磁盘上的 %s 不一致，已取消替换，请重启面板后再试", exe)
	}
	if err := os.Rename(next.Name(), exe); err != nil {
		return fmt.Errorf("替换面板程序失败：%w", err)
	}
	return nil
}

func programEntry(archive io.ReaderAt, size int64) (*zip.File, error) {
	z, err := zip.NewReader(archive, size)
	if err != nil {
		return nil, fmt.Errorf("%w，无法读取 ZIP（%d 字节），请检查文件是否完整：%v", errPackage, size, err)
	}
	var program *zip.File
	for _, f := range z.File {
		if !f.Mode().IsRegular() || strings.ContainsAny(f.Name, "/\\") || f.Name == ".." {
			return nil, fmt.Errorf("%w，条目 %.120q 不符合要求，ZIP 只能包含根目录下的普通文件", errPackage, f.Name)
		}
		if f.Name == "serv-mgr" {
			if program != nil {
				return nil, fmt.Errorf("%w，根目录有多个同名的 serv-mgr 文件", errPackage)
			}
			if f.UncompressedSize64 == 0 || f.UncompressedSize64 > maxProgram {
				return nil, fmt.Errorf("%w，serv-mgr 解压后为 %d 字节，程序须非空且不超过 %d MiB", errPackage, f.UncompressedSize64, maxProgram>>20)
			}
			program = f
		}
	}
	if program == nil {
		return nil, fmt.Errorf("%w，ZIP 根目录缺少 serv-mgr", errPackage)
	}
	return program, nil
}

func stageProgram(next *os.File, src io.Reader, size uint64, mode os.FileMode) error {
	// Read through EOF so archive/zip also verifies the size and CRC.
	n, err := io.Copy(next, io.LimitReader(src, maxProgram+1))
	if err != nil || uint64(n) != size {
		var fileErr *os.PathError
		if errors.As(err, &fileErr) {
			return fmt.Errorf("写入新程序失败：%w", err)
		}
		if err != nil {
			return fmt.Errorf("%w，serv-mgr 解压校验失败，请重新下载 ZIP：%v", errPackage, err)
		}
		return fmt.Errorf("%w，serv-mgr 应为 %d 字节，实际解压 %d 字节", errPackage, size, n)
	}
	if err := checkProgram(next, size); err != nil {
		return fmt.Errorf("%w，%v。需要 Linux/%s 的 ServMgr 程序包", errPackage, err, runtime.GOARCH)
	}
	if err = next.Chmod(mode); err != nil {
		return fmt.Errorf("设置程序执行权限失败：%w", err)
	}
	if err := next.Sync(); err != nil {
		return fmt.Errorf("同步新程序到磁盘失败：%w", err)
	}
	return nil
}

// Check the build target and loadable segments without running uploaded code.
// Build metadata identifies a compatible package, not a trusted publisher.
func checkProgram(file io.ReaderAt, size uint64) error {
	bin, err := elf.NewFile(file)
	if err != nil || (bin.Type != elf.ET_EXEC && bin.Type != elf.ET_DYN) {
		return errors.New("serv-mgr 不是有效的 Linux ELF 可执行文件")
	}
	if runtime.GOARCH == "amd64" && bin.Machine != elf.EM_X86_64 || runtime.GOARCH == "arm64" && bin.Machine != elf.EM_AARCH64 {
		return fmt.Errorf("ELF 架构 %s 与当前主机不匹配", bin.Machine)
	}
	entry := false
	for _, p := range bin.Progs {
		if p.Type != elf.PT_LOAD {
			continue
		}
		if p.Off > size || p.Filesz > size-p.Off {
			return errors.New("程序加载段超出文件长度，文件可能不完整")
		}
		if p.Flags&elf.PF_X != 0 && bin.Entry >= p.Vaddr && bin.Entry-p.Vaddr < p.Filesz {
			entry = true
		}
	}
	if !entry {
		return errors.New("找不到有效的程序入口")
	}
	info, err := buildinfo.Read(file)
	if err != nil {
		return fmt.Errorf("无法读取 Go 构建信息：%w", err)
	}
	if info.Path != "serv-mgr" || info.Main.Path != "serv-mgr" {
		return fmt.Errorf("程序模块 %.100q 与 ServMgr 不符", info.Main.Path)
	}
	var goos, arch string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "GOOS":
			goos = setting.Value
		case "GOARCH":
			arch = setting.Value
		}
	}
	if goos != "linux" || arch != runtime.GOARCH {
		return fmt.Errorf("程序构建平台 %s/%s 不匹配", goos, arch)
	}
	return nil
}
