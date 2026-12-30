package main

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mattn/go-isatty"
	_ "modernc.org/sqlite"
	"serv-mgr/internal/daemon"
	"serv-mgr/internal/monitor"
	"serv-mgr/internal/panel"
	"serv-mgr/internal/services"
	"serv-mgr/internal/system"
)

//go:generate npm run build
//go:embed public
var content embed.FS

//go:embed deploy/serv-mgr.service
var unitTemplate string

//go:embed VERSION
var lastVersion string

// The packager sets this before recording the successful build in VERSION.
var version string

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
func run() error {
	dir := flag.String("data-dir", "./data", "private database directory")
	bind := flag.String("bind", "", "override bind IP")
	port := flag.Int("port", 0, "override listening port")
	reset := flag.Bool("reset-password", false, "generate new initial password and exit (stop the server first)")
	flag.Parse()
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(64 << 20)
	}
	if err := os.MkdirAll(*dir, 0700); err != nil {
		return err
	}
	path, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	for {
		service := daemon.New(unitTemplate, path, *bind, *port)
		err = serve(path, *bind, *port, *reset, service)
		if err != nil {
			return err
		}
		select {
		case <-service.Handoff():
			if err = service.Start(); err == nil {
				return nil
			}
			log.Printf("systemd 接管失败，恢复手动运行：%v", err)
		default:
			return nil
		}
	}
}

// Only send the password to a terminal, never to journald or redirected logs.
func showInitialPassword(file string) {
	showPassword("初始密码", file)
}

func showWebDAVPassword(file string) {
	showPassword("WebDAV 初始密码", file)
}

func showPassword(label, file string) {
	for _, out := range []*os.File{os.Stdout, os.Stderr} {
		if isatty.IsTerminal(out.Fd()) {
			if password, err := os.ReadFile(file); err == nil {
				_, _ = fmt.Fprintf(out, "%s %s", label, password)
				return
			}
			break
		}
	}
	log.Printf("%s 文件 %s", label, file)
}

func serve(path, bind string, port int, reset bool, service *daemon.Manager) error {
	// A single connection keeps SQLite's page cache bounded and the PRAGMAs consistent.
	// Give new databases private permissions even in an existing shared directory.
	dbPath := filepath.Join(path, "panel.db")
	f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=3000; PRAGMA synchronous=NORMAL;
 PRAGMA cache_size=-1024; PRAGMA wal_autocheckpoint=256; PRAGMA journal_size_limit=2097152;`); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	app, err := panel.New(ctx, db, path, reset)
	if err != nil {
		return err
	}
	if reset {
		log.Printf("密码已重置，见 %s", filepath.Join(path, "initial-password"))
		return nil
	}
	if app.Generated {
		showInitialPassword(filepath.Join(path, "initial-password"))
	}
	if app.WebDAVGenerated {
		showWebDAVPassword(filepath.Join(path, "webdav-password"))
	}
	frontend, err := assets()
	if err != nil {
		return fmt.Errorf("无法加载前端资源，请运行 npm ci && npm run build 后重新编译：%w", err)
	}
	cfg := app.Config()
	if bind != "" {
		cfg.Bind = bind
	}
	if port != 0 {
		cfg.Port = port
	}
	if net.ParseIP(cfg.Bind) == nil || cfg.Port < 1 || cfg.Port > 65535 {
		return errors.New("无效的监听地址或端口")
	}
	app.Address = net.JoinHostPort(cfg.Bind, strconv.Itoa(cfg.Port))
	api := http.NewServeMux()
	if version == "" {
		version = strings.TrimSpace(lastVersion)
	}
	service.Register(api, version)
	if err = system.Register(ctx, api, db); err != nil {
		return err
	}
	if err = services.Register(ctx, api, db); err != nil {
		return err
	}
	shutdown, err := monitor.Start(ctx, api, db)
	if err != nil {
		return err
	}
	srv := &http.Server{Addr: app.Address, Handler: routes(app.Handler(api), frontend), ReadHeaderTimeout: 6 * time.Second,
		ReadTimeout: 3 * time.Minute, WriteTimeout: 12 * time.Minute, IdleTimeout: 65 * time.Second, MaxHeaderBytes: 16 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan error, 1)
	network := "tcp"
	if net.ParseIP(cfg.Bind).To4() != nil {
		network = "tcp4"
	}
	listener, err := net.Listen(network, app.Address)
	if err != nil {
		return err
	}
	var webDAVServer *http.Server
	var webDAVListener net.Listener
	var webDAVDone chan error
	if cfg.WebDAVEnabled {
		webDAVListener, err = net.Listen("tcp", cfg.WebDAVListen)
		if err != nil {
			_ = listener.Close()
			return fmt.Errorf("无法监听 WebDAV 地址 %s: %w", cfg.WebDAVListen, err)
		}
		webDAVServer = &http.Server{Addr: cfg.WebDAVListen, Handler: security(app.WebDAVHandler()), ReadHeaderTimeout: 6 * time.Second,
			ReadTimeout: 3 * time.Minute, WriteTimeout: 12 * time.Minute, IdleTimeout: 65 * time.Second, MaxHeaderBytes: 16 << 10,
			BaseContext: func(net.Listener) context.Context { return ctx }}
		webDAVDone = make(chan error, 1)
	}
	fmt.Printf("面板地址 http://%s\n", app.Address)
	go func() { done <- srv.Serve(listener) }()
	if webDAVServer != nil {
		fmt.Printf("WebDAV 监听 http://%s%s/\n", cfg.WebDAVListen, "/webdav")
		go func() { webDAVDone <- webDAVServer.Serve(webDAVListener) }()
	}
	select {
	case <-ctx.Done():
	case <-service.Handoff():
		cancel()
	case <-service.Updated():
		// Complete normal shutdown, then exit nonzero for Restart=on-failure.
		cancel()
		err = errors.New("面板程序已更新，退出并等待 systemd 或 Docker 重新启动")
	case err = <-done:
		cancel()
	case err = <-webDAVDone:
		cancel()
	}
	grace, stop := context.WithTimeout(context.Background(), 8*time.Second)
	defer stop()
	if err == http.ErrServerClosed {
		err = nil
	}
	var webDAVShutdown error
	if webDAVServer != nil {
		webDAVShutdown = webDAVServer.Shutdown(grace)
	}
	return errors.Join(err, srv.Shutdown(grace), webDAVShutdown, shutdown(grace))
}

func routes(api, frontend http.Handler) http.Handler {
	mux := http.NewServeMux()
	for _, old := range []string{"/terminal/preferences", "/settings/terminal"} {
		mux.Handle(old, http.RedirectHandler("/terminal/settings", http.StatusFound))
	}
	mux.Handle("/api/", api)
	mux.Handle("/webdav", api)
	mux.Handle("/webdav/", api)
	mux.Handle("/", frontend)
	return security(mux)
}

func security(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; font-src 'self'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
		next.ServeHTTP(w, r)
	})
}
