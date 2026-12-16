//go:build !linux

package system

import (
	"context"
	"net/http"
	"os"
)

func (*cleanupManager) download(http.ResponseWriter, *http.Request) {}

func (*cleanupManager) scan(context.Context, *cleanupJob) (*os.File, error) {
	return nil, os.ErrInvalid
}

func (*cleanupManager) remove(context.Context, *cleanupJob, *os.File) error {
	return os.ErrInvalid
}

// The HTTP handlers reject unsupported platforms before reaching these stubs.
// Keep the pure parsers and temporary-file tests portable.
func openFolder(dir string) (*os.Root, error) { return os.OpenRoot(dir) }
func keepPermissions(f *os.File, old os.FileInfo, _ *os.File) error {
	return f.Chmod(old.Mode().Perm())
}
func availableBytes(string) (int64, error) { return 0, os.ErrInvalid }
func owner(os.FileInfo) string             { return "" }

const readFlags = os.O_RDONLY

func renameWithin(*os.Root, string, string) error                     { return os.ErrInvalid }
func setPermissions(*os.Root, string, os.FileInfo, os.FileMode) error { return os.ErrInvalid }
