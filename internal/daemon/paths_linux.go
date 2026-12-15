package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// A root service must not launch a binary another account can replace.
func (m *Manager) checkPaths() error {
	for _, path := range []string{m.exe, m.dir} {
		for p := path; ; p = filepath.Dir(p) {
			st, err := os.Lstat(p)
			if err != nil {
				return err
			}
			if st.Mode()&os.ModeSymlink != 0 || st.Sys().(*syscall.Stat_t).Uid != 0 || st.Mode().Perm()&0022 != 0 {
				return fmt.Errorf("请将面板和数据放在 root 所有且其他用户不可写的固定目录中，检查路径 %s", p)
			}
			if p == m.exe && (!st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0) {
				return errors.New("找不到可执行的面板程序")
			}
			if p == "/" {
				break
			}
		}
	}
	return nil
}
