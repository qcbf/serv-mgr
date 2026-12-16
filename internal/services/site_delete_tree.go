package services

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

var errUnsafeSiteTree = errors.New("路径包含挂载点、经过符号链接或不是目录")

func removeSiteTree(directory string) error {
	// Pin the parent before unlinking and verify that opening it did not
	// traverse a symlink. Root.RemoveAll won't follow links in the subtree.
	parentName, name := path.Split(directory)
	parentName = path.Clean(parentName)
	parent, err := os.OpenRoot(parentName)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer parent.Close()

	info, err := parent.Lstat(name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errUnsafeSiteTree
	}
	fd, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer fd.Close()
	opened, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd.Fd()))
	if err != nil {
		return err
	}
	if opened != parentName {
		return errUnsafeSiteTree
	}
	mounts, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	defer mounts.Close()
	blocked, err := mountedSiteTree(mounts, directory)
	if err != nil {
		return err
	}
	if blocked {
		return errUnsafeSiteTree
	}
	return parent.RemoveAll(name)
}

func mountedSiteTree(mounts io.Reader, directory string) (bool, error) {
	decoded := strings.NewReplacer("\\040", " ", "\\011", "\t", "\\012", "\n", "\\134", "\\")
	lines := bufio.NewScanner(mounts)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) < 5 {
			continue
		}
		mount := decoded.Replace(fields[4])
		if pathWithin(mount, directory) || (mount != "/" && fields[3] != "/" && pathWithin(directory, mount)) {
			return true, nil
		}
	}
	return false, lines.Err()
}
