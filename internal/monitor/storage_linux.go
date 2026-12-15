package monitor

import "syscall"

func rootStorage() (total, used int64) {
	var fs syscall.Statfs_t
	if syscall.Statfs("/", &fs) != nil {
		return 0, 0
	}
	return int64(fs.Blocks) * int64(fs.Bsize), int64(fs.Blocks-fs.Bfree) * int64(fs.Bsize)
}
