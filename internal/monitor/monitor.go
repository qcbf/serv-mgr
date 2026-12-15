package monitor

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"time"

	"serv-mgr/internal/httpx"
)

type monitor struct {
	mu                      sync.RWMutex
	db                      *sql.DB
	cfg                     settings
	current                 status
	recent                  ring
	before                  baseline
	days                    map[string]transfer
	dirty                   map[string]bool
	pending                 []minute
	lastPeriodic, lastPurge int64
}

// Register mounts routes on the authenticated API mux and starts one sampler.
func Register(ctx context.Context, mux *http.ServeMux, db *sql.DB) error {
	_, err := Start(ctx, mux, db)
	return err
}

// Start is like Register, but returns an idempotent shutdown function that
// waits for the final partial minute to be committed before closing the DB.
func Start(ctx context.Context, mux *http.ServeMux, db *sql.DB) (func(context.Context) error, error) {
	m := &monitor{db: db}
	if err := m.restore(ctx); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	var finalErr error
	if runtime.GOOS == "linux" {
		c := &collector{proc: "/proc", sys: "/sys", distribution: distro(), before: m.before}
		m.tick(ctx, c)
		go func() {
			defer close(done)
			finalErr = m.run(ctx, c)
		}()
	} else {
		m.current.OS, m.current.Cores = runtime.GOOS, runtime.NumCPU()
		m.current.Host, _ = os.Hostname()
		m.current.Top, m.current.Interfaces = live(0), []string{}
		close(done)
	}
	mux.HandleFunc("GET /api/monitor/now", m.now)
	mux.HandleFunc("GET /api/monitor/history", m.getHistory)
	mux.HandleFunc("GET /api/monitor/top", m.top)
	mux.HandleFunc("GET /api/monitor/settings", func(w http.ResponseWriter, r *http.Request) {
		httpx.JSON(w, m.config())
	})
	mux.HandleFunc("POST /api/monitor/settings", m.configure)
	return func(wait context.Context) error {
		cancel()
		select {
		case <-done:
			return finalErr
		case <-wait.Done():
			return wait.Err()
		}
	}, nil
}

func (m *monitor) config() settings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func (m *monitor) run(ctx context.Context, c *collector) error {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			m.mu.Lock()
			err := m.flush(shutdown, time.Now())
			m.mu.Unlock()
			cancel()
			if err != nil {
				log.Printf("monitor final flush: %v", err)
			}
			return err
		case <-ticker.C:
			m.tick(ctx, c)
		}
	}
}

func (m *monitor) tick(ctx context.Context, c *collector) {
	now := time.Now()
	r := c.sample(now, m.config().Interface)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record(ctx, now, r, c.before)
}

func (m *monitor) record(ctx context.Context, now time.Time, r reading, b baseline) {
	ts := now.Unix()
	bucket := ts / 60 * 60
	if len(m.pending) == 0 || bucket != m.pending[len(m.pending)-1].TS {
		if err := m.flush(ctx, now); err != nil {
			log.Printf("monitor flush (will retry): %v", err)
			// A disk failure must not cause unlimited memory growth.
			if len(m.pending) >= 60 {
				m.pending = m.pending[1:]
			}
		}
		m.pending = append(m.pending, minute{point: point{metrics: metrics{TS: bucket}}})
	}
	periodic := m.cfg.SnapshotMinutes > 0 && (m.lastPeriodic == 0 || ts-m.lastPeriodic >= int64(m.cfg.SnapshotMinutes)*60 || ts < m.lastPeriodic)
	if periodic {
		m.lastPeriodic = ts
	}
	m.pending[len(m.pending)-1].capture(r, m.cfg, periodic)
	m.recent.push(r.Current.metrics)
	m.before = b
	day := now.Format(time.DateOnly)
	m.days[day] = m.days[day].plus(r.netDelta)
	m.dirty[day] = true
	r.OOM = m.recentOOM(ts)
	if r.oomKills > 0 {
		r.OOM = append([]oom{{ts, r.oomKills}}, r.OOM[:min(19, len(r.OOM))]...)
	}
	m.current = r.status
}

func (m *monitor) now(w http.ResponseWriter, r *http.Request) {
	m.mu.RLock()
	s := m.current
	s.Traffic = report(time.Now(), m.cfg, m.days)
	m.mu.RUnlock()
	httpx.JSON(w, s)
}

func (m *monitor) configure(w http.ResponseWriter, r *http.Request) {
	cfg := m.config()
	if !httpx.Decode(w, r, &cfg) {
		return
	}
	if !cfg.valid() {
		httpx.Error(w, 400, "请检查保留天数、快照间隔、阈值和流量设置")
		return
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		httpx.Error(w, 400, "监控设置无效")
		return
	}
	m.mu.Lock()
	if cfg.Interface != "" && cfg.Interface != m.cfg.Interface && !slices.Contains(m.current.Interfaces, cfg.Interface) {
		m.mu.Unlock()
		httpx.Error(w, 400, "指定网卡不存在")
		return
	}
	if _, err := m.db.ExecContext(r.Context(), saveState, "config", data); err != nil {
		m.mu.Unlock()
		httpx.Error(w, 500, "无法保存监控设置")
		return
	}
	if m.cfg.RetentionDays != cfg.RetentionDays {
		m.lastPurge = 0
	}
	m.cfg = cfg
	m.mu.Unlock()
	httpx.JSON(w, cfg)
}

func (m *monitor) getHistory(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	arg := func(key string, fallback int64) int64 {
		v := query.Get(key)
		if v == "" {
			return fallback
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return -1
		}
		return n
	}
	to := arg("to", time.Now().Unix())
	from := arg("from", to-7*86400)
	limit := arg("limit", 360)
	if from <= 0 || to <= from || to > 253402300799 || limit < 2 || limit > 1500 {
		httpx.Error(w, 400, "请输入有效的起止时间和点数（2 至 1500 个点）")
		return
	}
	h, err := m.history(r.Context(), from, to, limit)
	if err != nil {
		httpx.Error(w, 500, "无法读取监控历史")
		return
	}
	if query.Get("format") != "zip" {
		httpx.JSON(w, h)
		return
	}
	// Stream the archive directly, without buffering a second copy of the JSON.
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="history.zip"`)
	z := zip.NewWriter(w)
	entry, err := z.Create("history.json")
	if err == nil {
		err = json.NewEncoder(entry).Encode(h)
	}
	if closeErr := z.Close(); err == nil {
		err = closeErr
	}
	if err != nil && r.Context().Err() == nil {
		log.Printf("写入监控历史 ZIP 失败：%v", err)
	}
}

func (m *monitor) top(w http.ResponseWriter, r *http.Request) {
	at, err := strconv.ParseInt(r.URL.Query().Get("at"), 10, 64)
	if err != nil || at <= 0 {
		httpx.Error(w, 400, "请提供快照时间")
		return
	}
	s, err := m.nearest(r.Context(), at)
	if err != nil {
		httpx.Error(w, 500, "无法读取进程快照")
		return
	}
	httpx.JSON(w, s)
}
