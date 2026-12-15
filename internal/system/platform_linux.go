package system

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func renameWithin(d *os.Root, old, next string) error {
	parent, err := d.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	fd := int(parent.Fd())
	err = unix.Renameat2(fd, old, fd, next, unix.RENAME_NOREPLACE)
	if os.IsExist(err) {
		return errors.New("目标名称已存在")
	}
	return err
}

func setPermissions(d *os.Root, name string, before os.FileInfo, mode os.FileMode) error {
	f, err := d.OpenFile(name, readFlags|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	i, err := f.Stat()
	if err != nil || !os.SameFile(before, i) || revision(i) != revision(before) {
		return errors.New("目标已更改，请刷新重试")
	}
	if i.Mode().IsRegular() && i.Sys().(*syscall.Stat_t).Nlink > 1 {
		return errors.New("硬链接共享权限，请在终端修改")
	}
	return f.Chmod(i.Mode()&(os.ModeSticky|os.ModeSetgid|os.ModeSetuid) | mode)
}

// Open every component without following links. Keep the directory pinned
// through rename/unlink, including when browsing user-writable directories.
func openFolder(dir string) (*os.Root, error) {
	fd, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	for component := range strings.SplitSeq(strings.TrimPrefix(dir, "/"), "/") {
		if component == "" {
			continue
		}
		next, err := syscall.Openat(fd, component, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
		syscall.Close(fd)
		if err != nil {
			return nil, err
		}
		fd = next
	}
	defer syscall.Close(fd)
	return os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", fd))
}

// Refuse hard links, set-ID files and extended attributes. Replacing any of
// those with a plain file would silently change permissions or link semantics.
func keepPermissions(f *os.File, old os.FileInfo, oldFile *os.File) error {
	st := old.Sys().(*syscall.Stat_t)
	if st.Nlink != 1 || old.Mode()&(os.ModeSetgid|os.ModeSetuid|os.ModeSticky) != 0 {
		return errors.New("请在终端编辑有硬链接或特殊权限的文件")
	}
	n, err := syscall.Listxattr(fmt.Sprintf("/proc/self/fd/%d", oldFile.Fd()), nil)
	if err != nil && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	if n > 0 {
		return errors.New("文件含扩展属性，请在终端编辑以保留其权限")
	}
	if err := f.Chown(int(st.Uid), int(st.Gid)); err != nil {
		return err
	}
	return f.Chmod(old.Mode().Perm())
}

func availableBytes(dir string) (int64, error) {
	var fs syscall.Statfs_t
	err := syscall.Statfs(dir, &fs)
	return int64(fs.Bavail) * fs.Bsize, err
}

func owner(info os.FileInfo) string {
	st := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d", st.Uid, st.Gid)
}

const readFlags = os.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOCTTY
