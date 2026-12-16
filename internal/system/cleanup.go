package system

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"serv-mgr/internal/httpx"
)

type cleanupSchedule struct {
	Enabled    bool     `json:"enabled"`
	Time       string   `json:"time"`
	Weekday    int      `json:"weekday"` // -1 daily, otherwise time.Weekday
	Days       int      `json:"days"`
	Categories []string `json:"categories"`
}

type cleanupRequest struct {
	Action     string           `json:"action"`
	Confirm    bool             `json:"confirm"`
	ID         string           `json:"id"`
	Days       int              `json:"days"`
	Categories []string         `json:"categories"`
	Schedule   *cleanupSchedule `json:"schedule"`
}

type cleanupSample struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

type cleanupGroup struct {
	Total    int64           `json:"total"`
	Count    int             `json:"count"`
	Bytes    int64           `json:"bytes"`
	Samples  []cleanupSample `json:"samples,omitempty"`
	Retained []cleanupSample `json:"retained,omitempty"`
}

type cleanupProgress struct {
	ID        string `json:"id"`
	Phase     string `json:"phase"`
	Automatic bool   `json:"automatic"`
	Days      int    `json:"days"`
	Started   int64  `json:"started"`
	Finished  int64  `json:"finished,omitempty"`
	Location  string `json:"location,omitempty"`
	Scanned   int    `json:"scanned"`
	Count     int    `json:"count"`
	Bytes     int64  `json:"bytes"`
	Removed   int    `json:"removed"`
	Freed     int64  `json:"freed"`
	Skipped   int    `json:"skipped"`
	Errors    int    `json:"errors"`
}

type cleanupJob struct {
	cleanupProgress
	Groups     map[string]*cleanupGroup `json:"groups,omitempty"`
	Categories []string                 `json:"categories,omitempty"`
	Warnings   []string                 `json:"warnings,omitempty"`
	Error      string                   `json:"error,omitempty"`
}

func (j *cleanupJob) warn(p string, err error) {
	j.Errors++
	if len(j.Warnings) < 5 {
		j.Warnings = append(j.Warnings, fmt.Sprintf("%.240s · %.240s", p, err))
	}
}

type cleanupManager struct {
	ctx      context.Context
	db       *sql.DB
	writes   *sync.Mutex
	mu       sync.Mutex
	schedule cleanupSchedule
	next     string
	history  []cleanupJob
	job      cleanupJob
	cancel   context.CancelFunc
	preview  *os.File
	// An empty prefix means the host filesystem. Tests use a private tree.
	prefix string
}

func newCleanupManager(ctx context.Context, db *sql.DB, writes *sync.Mutex) (*cleanupManager, error) {
	m := &cleanupManager{ctx: ctx, db: db, writes: writes,
		schedule: cleanupSchedule{Time: "03:00", Weekday: -1, Days: 7, Categories: []string{"system", "web", "journal", "packages"}}}
	if db == nil || runtime.GOOS != "linux" {
		return m, nil
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS system_cleanup (
		id INTEGER PRIMARY KEY CHECK(id=1), schedule BLOB, next TEXT NOT NULL DEFAULT '', history BLOB
	);
	INSERT OR IGNORE INTO system_cleanup(id) VALUES(1);`); err != nil {
		return nil, err
	}
	var cfg, history []byte
	if err := db.QueryRowContext(ctx, "SELECT schedule,next,history FROM system_cleanup WHERE id=1").Scan(&cfg, &m.next, &history); err != nil {
		return nil, err
	}
	if len(cfg) > 0 {
		var s cleanupSchedule
		if json.Unmarshal(cfg, &s) != nil || s.validate() != nil {
			return nil, errors.New("清理计划数据无效")
		}
		m.schedule = s
	}
	if len(history) > 0 {
		if err := json.Unmarshal(history, &m.history); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func validCategories(ids []string) bool {
	if len(ids) == 0 || len(ids) > len(cleanupCategories) {
		return false
	}
	for i, id := range ids {
		if slices.Contains(ids[:i], id) || !slices.ContainsFunc(cleanupCategories, func(c cleanupCategory) bool { return c.ID == id }) {
			return false
		}
	}
	return true
}

func (s cleanupSchedule) validate() error {
	if _, err := time.Parse("15:04", s.Time); err != nil || len(s.Time) != 5 || s.Weekday < -1 || s.Weekday > 6 {
		return errors.New("请选择有效的执行周期和时间")
	}
	if s.Days < 1 || s.Days > 3650 {
		return errors.New("请保留 1 至 3650 天")
	}
	if (s.Enabled || len(s.Categories) > 0) && !validCategories(s.Categories) {
		return errors.New("请选择有效的清理类别")
	}
	return nil
}

// Compare local calendar minutes, so a repeated hour cannot trigger twice and
// a skipped hour is caught on the first tick after it. Re-read the host zone
// because the panel can change it without restarting Go's time.Local.
const cleanupMinute = "2006-01-02 15:04"

func cleanupNow() time.Time {
	now := time.Now()
	if link, err := os.Readlink("/etc/localtime"); err == nil {
		if _, name, ok := strings.Cut(link, "zoneinfo/"); ok {
			if loc, err := time.LoadLocation(name); err == nil {
				return now.In(loc)
			}
		}
	}
	return now
}

func (s cleanupSchedule) nextAfter(now time.Time) string {
	if !s.Enabled {
		return ""
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, now.Location())
	if now.Format("15:04") >= s.Time {
		day = day.AddDate(0, 0, 1)
	}
	if s.Weekday >= 0 {
		day = day.AddDate(0, 0, (s.Weekday-int(day.Weekday())+7)%7)
	}
	return day.Format(time.DateOnly) + " " + s.Time
}

func (m *cleanupManager) save(s cleanupSchedule, now time.Time) error {
	if err := s.validate(); err != nil {
		return err
	}
	if m.db == nil {
		return errors.New("清理计划数据库不可用")
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	next := s.nextAfter(now)
	if _, err = m.db.ExecContext(m.ctx, "UPDATE system_cleanup SET schedule=?,next=? WHERE id=1", b, next); err != nil {
		return err
	}
	m.schedule, m.next = s, next
	return nil
}

func (m *cleanupManager) loop() {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-m.ctx.Done():
			m.mu.Lock()
			m.discard()
			m.mu.Unlock()
			return
		case <-tick.C:
			m.due(cleanupNow())
		}
	}
}

func (m *cleanupManager) due(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.preview != nil && now.Unix()-m.job.Finished >= 12*3600 {
		m.discard()
		m.job.Phase = "expired"
	}
	if !m.schedule.Enabled || m.next == "" || m.next > now.Format(cleanupMinute) || m.cancel != nil || m.ctx.Err() != nil {
		return
	}
	// Claim the occurrence before starting. Downtime only causes one catch-up.
	next := m.schedule.nextAfter(now)
	res, err := m.db.ExecContext(m.ctx, "UPDATE system_cleanup SET next=? WHERE id=1 AND next=?", next, m.next)
	if err != nil {
		log.Printf("无法更新清理时间 %v", err)
		return
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return
	}
	m.next = next
	m.start(m.schedule.Days, m.schedule.Categories)
}

func (m *cleanupManager) read(*http.Request) (data, error) {
	now := cleanupNow()
	m.mu.Lock()
	defer m.mu.Unlock()
	return data{"categories": cleanupCategories, "job": m.job, "schedule": m.schedule, "next": m.next,
		"zone": now.Format("MST -07:00"), "history": m.history}, nil
}

func (m *cleanupManager) handle(w http.ResponseWriter, r *http.Request) {
	if runtime.GOOS != "linux" {
		httpx.Error(w, 501, "仅支持 Linux 主机")
		return
	}
	if os.Geteuid() != 0 {
		httpx.Error(w, 403, "清理需要以 root 身份运行面板")
		return
	}
	var req cleanupRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	if !req.Confirm {
		httpx.Error(w, 400, "需要确认系统操作")
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if req.Action == "cancel" && m.cancel != nil && req.ID == m.job.ID {
		m.cancel()
	} else if m.cancel != nil {
		httpx.Error(w, 409, "已有任务在运行，请稍后重试")
		return
	} else {
		switch req.Action {
		case "scan":
			if req.Days < 1 || req.Days > 3650 {
				httpx.Error(w, 400, "请保留 1 至 3650 天")
				return
			}
			m.start(req.Days, nil)
		case "clean":
			if m.preview == nil || req.ID != m.job.ID || m.job.Phase != "ready" {
				httpx.Error(w, 409, "扫描结果已失效，请重新扫描")
				return
			}
			if !validCategories(req.Categories) {
				httpx.Error(w, 400, "请选择有效的清理类别")
				return
			}
			for _, id := range req.Categories {
				if g := m.job.Groups[id]; g == nil || g.Count == 0 {
					httpx.Error(w, 400, "所选类别没有可清理的文件")
					return
				}
			}
			if !m.writes.TryLock() {
				httpx.Error(w, 409, "另一项系统更改正在执行，请稍后重试")
				return
			}
			j, manifest := m.job, m.preview
			m.preview = nil
			j.Phase, j.Finished, j.Categories = "cleaning", 0, req.Categories
			j.Warnings = slices.Clone(j.Warnings)
			m.launch(j, manifest)
		case "schedule":
			if req.Schedule == nil {
				httpx.Error(w, 400, "缺少清理计划")
				return
			}
			if err := m.save(*req.Schedule, cleanupNow()); err != nil {
				httpx.Error(w, 400, err.Error())
				return
			}
		default:
			httpx.Error(w, 400, "不支持此清理操作")
			return
		}
	}
	httpx.JSON(w, data{"ok": true})
}

func (m *cleanupManager) discard() {
	if m.preview != nil {
		_ = m.preview.Close()
		m.preview = nil
	}
}

func (m *cleanupManager) start(days int, categories []string) {
	m.discard()
	p := cleanupProgress{ID: rand.Text(), Phase: "scanning", Started: time.Now().Unix(), Days: days, Automatic: len(categories) > 0}
	m.launch(cleanupJob{cleanupProgress: p, Categories: categories, Groups: make(map[string]*cleanupGroup)}, nil)
}

// The worker owns the manifest and mutable groups. Only value snapshots of
// counters are published while it runs, so concurrent status reads are cheap.
func (m *cleanupManager) launch(j cleanupJob, manifest *os.File) {
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancel = cancel
	m.job = cleanupJob{cleanupProgress: j.cleanupProgress}
	go func() {
		defer cancel()
		var err error
		if manifest == nil {
			manifest, err = m.scan(ctx, &j)
			if err == nil && j.Automatic {
				for !m.writes.TryLock() {
					j.Location = "等待其他系统操作完成"
					m.publish(j.cleanupProgress)
					select {
					case <-ctx.Done():
						err = ctx.Err()
					case <-time.After(time.Second):
					}
					if err != nil {
						break
					}
				}
				if err == nil {
					j.Phase = "cleaning"
					j.Location = ""
					m.publish(j.cleanupProgress)
				}
			}
		}
		if j.Phase == "cleaning" {
			err = m.remove(ctx, &j, manifest)
			m.writes.Unlock()
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.cancel = nil
		j.Location = ""
		j.Finished = time.Now().Unix()
		switch {
		case ctx.Err() != nil:
			j.Phase = "cancelled"
		case err != nil:
			j.Phase = "failed"
			j.Error = err.Error()
		case j.Phase == "scanning":
			j.Phase = "ready"
			m.preview, manifest = manifest, nil
		default:
			j.Phase = "done"
		}
		if manifest != nil {
			_ = manifest.Close()
		}
		if j.Phase != "ready" {
			j.Groups = nil
		}
		if len(j.Categories) > 0 {
			m.history = append([]cleanupJob{j}, m.history[:min(len(m.history), 9)]...)
			if m.db != nil {
				b, _ := json.Marshal(m.history)
				if _, err := m.db.ExecContext(m.ctx, "UPDATE system_cleanup SET history=? WHERE id=1", b); err != nil {
					j.warn("保存清理记录", err)
				}
			}
		}
		m.job = j
	}()
}

func (m *cleanupManager) publish(p cleanupProgress) {
	m.mu.Lock()
	m.job.cleanupProgress = p
	m.mu.Unlock()
}
