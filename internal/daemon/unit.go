package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Publish a complete unit and fail if another file appeared after inspection.
func (m *Manager) create() error {
	return m.writeUnit("", m.expected)
}

func (m *Manager) writeUnit(previous, next string) error {
	tmp, err := os.CreateTemp(filepath.Dir(m.path), ".serv-mgr-unit-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.WriteString(next); err == nil {
		err = tmp.Chmod(0644)
	}
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if previous == "" {
		return os.Link(tmp.Name(), m.path)
	}
	if !m.matchesText(previous) {
		return errors.New("服务文件已变化，已取消更新")
	}
	return os.Rename(tmp.Name(), m.path)
}

// Changing RestartSec only needs daemon-reload. The live process and enablement
// symlinks stay in place. A failed reload restores the previous unit.
func (m *Manager) upgrade(ctx context.Context) error {
	old := m.legacyUnit()
	if err := m.writeUnit(old, m.expected); err != nil {
		return err
	}
	err := m.command(ctx, "daemon-reload")
	if err == nil {
		return nil
	}
	if undo := m.writeUnit(m.expected, old); undo != nil {
		return errors.Join(err, undo)
	}
	recovery, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return errors.Join(err, m.command(recovery, "daemon-reload"))
}

func (m *Manager) unlink() error {
	if !m.matches() {
		return errors.New("服务文件已变化，已取消移除")
	}
	return os.Remove(m.path)
}

func (m *Manager) install(ctx context.Context) error {
	if err := m.create(); err != nil {
		return fmt.Errorf("创建服务文件失败：%w", err)
	}
	err := m.command(ctx, "daemon-reload")
	if err == nil {
		status := m.inspect(ctx)
		if status.Issue != "" || !status.Installed {
			err = fmt.Errorf("systemd 未正确加载服务。%s", status.Issue)
		} else {
			err = m.command(ctx, "enable")
			if err == nil {
				return nil
			}
		}
	}
	recovery, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if !m.matches() {
		return errors.Join(err, errors.New("服务文件已变化，请手工检查"))
	}
	if s := m.inspect(recovery); s.Enabled && s.Issue == "" {
		if undo := m.command(recovery, "disable"); undo != nil {
			return errors.Join(err, undo)
		}
	}
	if undo := m.unlink(); undo != nil {
		return errors.Join(err, undo)
	}
	return errors.Join(err, m.command(recovery, "daemon-reload"))
}

func (m *Manager) remove(ctx context.Context, enabled bool) error {
	previous := m.expected
	if m.matchesText(m.legacyUnit()) {
		previous = m.legacyUnit()
	}
	// Never stop the live web process from its own request handler.
	if enabled {
		if err := m.command(ctx, "disable"); err != nil {
			return err
		}
	}
	err := m.unlink()
	if err == nil {
		err = m.command(ctx, "daemon-reload")
		if err == nil {
			return nil
		}
		if undo := m.writeUnit("", previous); undo != nil {
			return errors.Join(err, undo)
		}
	}
	if !m.matches() {
		return err
	}
	recovery, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if undo := m.command(recovery, "daemon-reload"); undo != nil {
		return errors.Join(err, undo)
	}
	if enabled {
		return errors.Join(err, m.command(recovery, "enable"))
	}
	return err
}
