package hostcmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCappedBuffer(t *testing.T) {
	var out cappedBuffer
	src := bytes.NewBuffer(make([]byte, 768<<10))
	n, err := io.Copy(&out, struct{ io.Reader }{src})
	if err != nil || n != 768<<10 || out.buf.Len() != 512<<10 {
		t.Fatalf("read %d kept %d err %v", n, out.buf.Len(), err)
	}
}

func TestOutput(t *testing.T) {
	if os.Getenv("SERV_MGR_TEST_COMMAND") == "1" {
		os.Stdout.WriteString(strings.Repeat("a", 3000) + " end\n")
		os.Exit(1)
	}
	t.Setenv("SERV_MGR_TEST_COMMAND", "1")
	out, err := Output(t.Context(), 10*time.Second, os.Args[0], "-test.run=^TestOutput$")
	if out != "" || err == nil || !strings.HasSuffix(err.Error(), " end") || strings.Contains(err.Error(), strings.Repeat("a", 1601)) {
		t.Fatalf("unexpected result %q %v", out, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Check(ctx, time.Second, os.Args[0]); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}

func TestConcurrentInstall(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	installing.Lock()
	defer installing.Unlock()
	if err := Install(t.Context(), "install", "dummy"); err == nil || !strings.Contains(err.Error(), "正在安装") {
		t.Fatalf("expected busy error, got %v", err)
	}
}
