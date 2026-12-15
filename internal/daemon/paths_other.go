//go:build !linux

package daemon

import "errors"

func (m *Manager) checkPaths() error { return errors.New("需要 Linux 和 systemd") }
