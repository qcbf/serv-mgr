package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"serv-mgr/internal/hostcmd"
)

const (
	swapPath  = "/serv-mgr.swap"
	fstabLine = swapPath + " none swap sw,nofail 0 0 # serv-mgr"
	mib       = int64(1 << 20)
)

type swapDevice struct {
	Path     string
	Type     string
	Total    int64
	Used     int64
	Priority int
}

func parseSwap(s string) []swapDevice {
	result := []swapDevice{}
	for l := range strings.SplitSeq(s, "\n") {
		f := strings.Fields(l)
		if len(f) != 5 {
			continue
		}
		total, e1 := strconv.ParseInt(f[2], 10, 64)
		used, e2 := strconv.ParseInt(f[3], 10, 64)
		priority, e3 := strconv.Atoi(f[4])
		if e1 == nil && e2 == nil && e3 == nil {
			result = append(result, swapDevice{f[0], f[1], total * 1024, used * 1024, priority})
		}
	}
	return result
}

func swapDevices() ([]swapDevice, error) {
	b, err := os.ReadFile("/proc/swaps")
	if err != nil {
		return nil, err
	}
	return parseSwap(string(b)), nil
}

func availableMemory() int64 {
	b, _ := os.ReadFile("/proc/meminfo")
	for l := range strings.SplitSeq(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) >= 2 && f[0] == "MemAvailable:" {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			return kb * 1024
		}
	}
	return 0
}

func panelSwap() (exists, managed bool, size int64) {
	info, err := os.Lstat(swapPath)
	if os.IsNotExist(err) {
		return false, false, 0
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || owner(info) != "0:0" {
		return true, false, 0
	}
	f, err := os.Open(swapPath)
	if err != nil {
		return true, false, 0
	}
	defer f.Close()
	// Linux swap v1 header: 1024 boot bytes, three uint32 fields, 16-byte
	// UUID, then a 16-byte volume label. Only manage files we labelled.
	var label [16]byte
	_, err = f.ReadAt(label[:], 1052)
	return true, err == nil && string(bytes.TrimRight(label[:], "\x00")) == "serv-mgr", info.Size()
}

func updateFstab(text string, enable bool) (string, error) {
	var b strings.Builder
	for part := range strings.SplitAfterSeq(text, "\n") {
		line := strings.TrimSpace(part)
		if line == fstabLine {
			continue
		}
		f := strings.Fields(line)
		if len(f) > 0 && (f[0] == swapPath || f[0] == "LABEL=serv-mgr") {
			return "", errors.New("/etc/fstab 中已有其他配置引用此文件")
		}
		b.WriteString(part)
	}
	if enable {
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteString("\n")
		}
		b.WriteString(fstabLine + "\n")
	}
	return b.String(), nil
}

func setPersist(enable bool) error {
	before, err := loadText("/etc/fstab")
	if err != nil {
		return err
	}
	after, err := updateFstab(before, enable)
	if err != nil || before == after {
		return err
	}
	return storeText("/etc/fstab", after, digest(before), 0644)
}

func swapInfo(_ *http.Request) (data, error) {
	devices, err := swapDevices()
	if err != nil {
		return nil, err
	}
	active := false
	for _, dev := range devices {
		if dev.Path == swapPath {
			active = true
		}
	}
	exists, managed, size := panelSwap()
	fstab, _ := loadText("/etc/fstab")
	free, _ := availableBytes("/")
	return data{"devices": devices, "active": active, "managed": managed, "exists": exists,
		"size": size, "path": swapPath, "persistent": strings.Contains(fstab, fstabLine),
		"free": free, "available": availableMemory(), "installed": installed("mkswap") && installed("swapon") && installed("swapoff"),
		"apt": installed("apt-get")}, nil
}

func createSwap(ctx context.Context, size int) error {
	if size <= 0 {
		return errors.New("请输入交换文件大小（MiB）")
	}
	free, err := availableBytes("/")
	if err != nil {
		return err
	}
	if int64(size) > free/mib {
		return fmt.Errorf("磁盘空间不足，当前可用 %d MiB", free/mib)
	}
	f, err := os.OpenFile(swapPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	keep := false
	defer func() {
		if !keep {
			os.Remove(swapPath)
		}
	}()
	// Avoid sparse extents and large allocations on very small machines.
	var buf [64 << 10]byte
	for i := 0; i < size*16; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := f.Write(buf[:]); err != nil {
			return err
		}
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := run(ctx, "mkswap", "-L", "serv-mgr", swapPath); err != nil {
		return err
	}
	keep = true
	return nil
}

func changeSwap(ctx context.Context, c change) error {
	if c.Action == "install" {
		return install(ctx, "util-linux")
	}
	devices, err := swapDevices()
	if err != nil {
		return err
	}
	active := false
	var used int64
	for _, dev := range devices {
		if dev.Path == swapPath {
			active = true
			used = dev.Used
		}
	}
	exists, managed, _ := panelSwap()
	if c.Action == "create" {
		if exists || active {
			return errors.New("交换文件已存在")
		}
		if err := createSwap(ctx, c.Size); err != nil {
			return err
		}
	} else if !managed {
		return errors.New("只能管理由面板创建的交换文件")
	}
	switch c.Action {
	case "create", "enable":
		if active {
			return errors.New("交换文件已启用")
		}
		if err := run(ctx, "swapon", swapPath); err != nil {
			return fmt.Errorf("交换文件已保留，未能启用。%w", err)
		}
		if err := setPersist(c.Persist); err != nil {
			return fmt.Errorf("已启用，但开机设置更新失败。%w", err)
		}
		return nil
	case "persist":
		return setPersist(c.Persist)
	case "disable":
		if active {
			if used > 0 && availableMemory() < used {
				return errors.New("可用内存不足，请释放内存后再关闭 Swap")
			}
			if _, err := hostcmd.Output(ctx, 100*time.Second, "swapoff", swapPath); err != nil {
				return err
			}
		}
		if err := setPersist(false); err != nil {
			return fmt.Errorf("已停用，但开机设置更新失败。%w", err)
		}
		return nil
	case "remove":
		if active {
			return errors.New("请先停用交换文件")
		}
		if err := setPersist(false); err != nil {
			return err
		}
		return os.Remove(swapPath)
	default:
		return errAction
	}
}
