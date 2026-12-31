// Package hostcmd runs local administration commands without a shell.
package hostcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Discard excess output while still draining the child's pipes.
type cappedBuffer struct{ buf bytes.Buffer }

func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := min(len(p), (512<<10)-b.buf.Len())
	_, _ = b.buf.Write(p[:n])
	return len(p), nil
}

// Run returns combined output, including any diagnostics on failure.
func Run(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = append(os.Environ(), "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive")
	var out cappedBuffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return out.buf.String(), err
}

// Output trims successful output. On failure, keep diagnostics bounded and
// wrap the underlying error without exposing the argument list.
func Output(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	out, err := Run(ctx, timeout, name, args...)
	out = strings.TrimSpace(out)
	if err != nil {
		const limit = 1600
		if len(out) > limit {
			out = out[len(out)-limit:]
		}
		return "", fmt.Errorf("%s 执行失败 (%w)\n%s", name, err, out)
	}
	return out, nil
}

func Check(ctx context.Context, timeout time.Duration, name string, args ...string) error {
	_, err := Output(ctx, timeout, name, args...)
	return err
}

// The system and service APIs have separate write locks but share one APT database.
// Only callers' fixed options and package names may be used here.
var installing sync.Mutex

func Install(ctx context.Context, args ...string) error {
	if !installing.TryLock() {
		return errors.New("正在安装其他软件包，请稍后再试")
	}
	defer installing.Unlock()
	if err := Check(ctx, 4*time.Minute, "apt-get", "-q", "update"); err != nil {
		return err
	}
	return Check(ctx, 6*time.Minute, "apt-get", args...)
}
