package services

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"serv-mgr/internal/hostcmd"
	"serv-mgr/internal/httpx"
)

const (
	certificateDir   = "/var/lib/serv-mgr-certs"
	renewRetryDelay  = 12 * time.Hour
	reloadRetryDelay = time.Hour
)

type certificateManager struct {
	db     *sql.DB
	files  string
	writes *sync.Mutex
	wake   chan struct{}
	active atomic.Pointer[managedCertificate]
}

type managedCertificate struct {
	ID          string
	Domains     string
	Method      string
	DNSAccount  string
	AutoRenew   bool
	Queued      bool
	Pending     string
	LastAttempt int64
	Failure     string
}

type certificateRow struct {
	ID          string   `json:"id"`
	Domains     []string `json:"domains"`
	Method      string   `json:"method"`
	DNSAccount  string   `json:"dnsAccount,omitempty"`
	AutoRenew   bool     `json:"autoRenew"`
	Busy        bool     `json:"busy"`
	Deploy      bool     `json:"pendingReload"`
	LastAttempt int64    `json:"lastAttempt,omitempty"`
	Failure     string   `json:"failure,omitempty"`
	Expires     int64    `json:"expires,omitempty"`
}

type dnsAccount struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Key      string `json:"-"`
	Secret   string `json:"-"`
}

func newCertificateManager(ctx context.Context, db *sql.DB, writes *sync.Mutex) (*certificateManager, error) {
	_, err := db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS website_dns_accounts (
	id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, provider TEXT NOT NULL,
	api_key TEXT NOT NULL, api_secret TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS website_certificates (
	id TEXT PRIMARY KEY, domains TEXT NOT NULL, method TEXT NOT NULL,
	dns_account TEXT NOT NULL, auto_renew INTEGER NOT NULL, queued INTEGER NOT NULL DEFAULT 1,
	pending TEXT NOT NULL DEFAULT '', last_attempt INTEGER NOT NULL DEFAULT 0, failure TEXT NOT NULL DEFAULT ''
);`)
	if err != nil {
		return nil, err
	}
	return &certificateManager{db: db, files: certificateDir, writes: writes, wake: make(chan struct{}, 1)}, nil
}

func newID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func validID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

func certificatePath(dir, id string) string {
	return filepath.Join(dir, id+".pem")
}

func readCertificate(path string) (*x509.Certificate, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("证书 PEM 数据无效")
	}
	return x509.ParseCertificate(block.Bytes)
}

func certificateDomains(input, method string) ([]string, error) {
	var domains []string
	seen := make(map[string]bool)
	for _, item := range strings.FieldsFunc(input, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == '，'
	}) {
		domain := strings.ToLower(strings.TrimSuffix(item, "."))
		base := strings.TrimPrefix(domain, "*.")
		if !validDomain(base) || (base != domain && method != "dns") {
			return nil, errors.New("请输入完整域名，泛域名（如 *.example.com）请选择 DNS 验证")
		}
		if !seen[domain] {
			domains = append(domains, domain)
			seen[domain] = true
		}
	}
	if len(domains) == 0 || len(domains) > 100 {
		return nil, errors.New("请输入 1 至 100 个域名")
	}
	return domains, nil
}

const certificateSelect = `SELECT id, domains, method, dns_account, auto_renew, queued, pending, last_attempt, failure
	FROM website_certificates`

func (c *managedCertificate) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&c.ID, &c.Domains, &c.Method, &c.DNSAccount, &c.AutoRenew, &c.Queued, &c.Pending, &c.LastAttempt, &c.Failure)
}

func (m *certificateManager) certificates(ctx context.Context, where string) ([]managedCertificate, error) {
	rows, err := m.db.QueryContext(ctx, certificateSelect+where)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var certs []managedCertificate
	for rows.Next() {
		var c managedCertificate
		if err := c.scan(rows); err != nil {
			return nil, err
		}
		certs = append(certs, c)
	}
	return certs, rows.Err()
}

func (m *certificateManager) get(ctx context.Context, id string) (managedCertificate, error) {
	var c managedCertificate
	err := c.scan(m.db.QueryRowContext(ctx, certificateSelect+" WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		err = errors.New("证书不存在")
	}
	return c, err
}

func (m *certificateManager) list(ctx context.Context) ([]certificateRow, []dnsAccount, error) {
	certs, err := m.certificates(ctx, " ORDER BY rowid DESC")
	if err != nil {
		return nil, nil, err
	}
	active := m.active.Load()
	out := make([]certificateRow, 0, len(certs))
	for _, c := range certs {
		row := certificateRow{
			ID: c.ID, Domains: strings.Fields(c.Domains), Method: c.Method, DNSAccount: c.DNSAccount,
			AutoRenew: c.AutoRenew, Busy: c.Queued || (active != nil && active.ID == c.ID), Deploy: c.Pending != "",
			LastAttempt: c.LastAttempt, Failure: c.Failure,
		}
		leaf, err := readCertificate(certificatePath(m.files, c.ID))
		if err == nil {
			row.Expires = leaf.NotAfter.Unix()
		} else if !os.IsNotExist(err) && row.Failure == "" {
			row.Failure = "读取证书失败，" + err.Error()
		}
		out = append(out, row)
	}
	rows, err := m.db.QueryContext(ctx, "SELECT id, name, provider FROM website_dns_accounts ORDER BY name")
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	accounts := make([]dnsAccount, 0)
	for rows.Next() {
		var a dnsAccount
		if err := rows.Scan(&a.ID, &a.Name, &a.Provider); err != nil {
			return nil, nil, err
		}
		accounts = append(accounts, a)
	}
	return out, accounts, rows.Err()
}

type certificateInput struct {
	Op, ID, Domain, Domains, Method, DNSAccount string
	Name, Provider, Key, Secret                 string
	AutoRenew, Agree                            bool
}

func (m *certificateManager) action(w http.ResponseWriter, r *http.Request) {
	var a certificateInput
	if !httpx.Decode(w, r, &a) {
		return
	}
	if err := m.apply(r.Context(), a); err != nil {
		httpx.Error(w, 400, err.Error())
		return
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
	httpx.JSON(w, map[string]bool{"ok": true})
}

func (m *certificateManager) apply(ctx context.Context, a certificateInput) error {
	switch a.Op {
	case "save-dns", "delete-dns":
		return m.changeDNSAccount(ctx, a)
	case "request":
		return m.request(ctx, a)
	case "auto-bind":
		return m.bind(ctx, "", a.Domain)
	}
	if !validID(a.ID) {
		return errors.New("证书编号无效")
	}
	c, err := m.get(ctx, a.ID)
	if err != nil {
		return err
	}
	switch a.Op {
	case "bind":
		return m.bind(ctx, c.ID, a.Domain)
	case "settings":
		if err := m.validateDNSAccount(ctx, c.Method, a.DNSAccount); err != nil {
			return err
		}
		_, err = m.db.ExecContext(ctx, `UPDATE website_certificates SET dns_account = ?, auto_renew = ? WHERE id = ?`,
			a.DNSAccount, a.AutoRenew, c.ID)
	case "retry", "delete":
		if active := m.active.Load(); active != nil && active.ID == c.ID {
			return errors.New("证书操作正在执行，请稍后重试")
		}
		if a.Op == "retry" {
			_, err = m.db.ExecContext(ctx, "UPDATE website_certificates SET queued = 1 WHERE id = ?", c.ID)
		} else {
			err = m.deleteCertificate(ctx, c.ID)
		}
	default:
		err = errors.New("不支持的证书操作")
	}
	return err
}

func (m *certificateManager) request(ctx context.Context, a certificateInput) error {
	if !a.Agree {
		return errors.New("请先同意 Let’s Encrypt 服务条款")
	}
	if a.Method != "dns" && a.Method != "http" {
		return errors.New("请选择验证方式")
	}
	domains, err := certificateDomains(a.Domains, a.Method)
	if err != nil {
		return err
	}
	if err = m.validateDNSAccount(ctx, a.Method, a.DNSAccount); err != nil {
		return err
	}
	if a.Method == "http" {
		if err = checkHTTPSites(ctx, domains); err != nil {
			return err
		}
	}
	_, err = m.db.ExecContext(ctx, `INSERT INTO website_certificates (id, domains, method, dns_account, auto_renew)
		VALUES (?, ?, ?, ?, ?)`, newID(), strings.Join(domains, " "), a.Method, a.DNSAccount, a.AutoRenew)
	return err
}

func certificateValidAt(leaf *x509.Certificate, now time.Time) bool {
	return !now.Before(leaf.NotBefore) && now.Before(leaf.NotAfter)
}

func (m *certificateManager) matchingCertificate(ctx context.Context, domain string) (string, error) {
	certs, err := m.certificates(ctx, " ORDER BY rowid DESC")
	if err != nil {
		return "", err
	}
	now := time.Now()
	var bestID string
	var bestExpiry time.Time
	var bestExact bool
	for _, c := range certs {
		leaf, err := readCertificate(certificatePath(m.files, c.ID))
		if err != nil || !certificateValidAt(leaf, now) || leaf.VerifyHostname(domain) != nil {
			continue
		}
		exact := slices.ContainsFunc(leaf.DNSNames, func(name string) bool {
			return strings.EqualFold(strings.TrimSuffix(name, "."), domain)
		})
		if bestID == "" || (exact && !bestExact) || (exact == bestExact && leaf.NotAfter.After(bestExpiry)) {
			bestID, bestExpiry, bestExact = c.ID, leaf.NotAfter, exact
		}
	}
	if bestID == "" {
		// An empty ID uses the certificate previously issued for this site by Certbot.
		leaf, err := siteCertificate(site{Domain: domain})
		if err != nil || !certificateValidAt(leaf, now) {
			return "", errors.New("没有覆盖此域名的有效证书，请先申请证书")
		}
	}
	return bestID, nil
}

func (m *certificateManager) bind(ctx context.Context, id, domain string) error {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if !validDomain(domain) {
		return errors.New("请选择网站")
	}
	if id != "" {
		leaf, err := readCertificate(certificatePath(m.files, id))
		if err != nil {
			return errors.New("证书尚未签发或无法读取")
		}
		if !certificateValidAt(leaf, time.Now()) {
			return errors.New("证书当前无效，请先续签")
		}
		if err := leaf.VerifyHostname(domain); err != nil {
			return errors.New("证书未覆盖此网站的域名")
		}
	}
	s, old, err := readSite(configPath(domain), domain)
	if err != nil {
		return err
	}
	if s.HTTPS && (id == "" || s.Certificate == id) {
		return nil
	}
	if id == "" {
		id, err = m.matchingCertificate(ctx, domain)
		if err != nil {
			return err
		}
	}
	s.HTTPS, s.Certificate = true, id
	return changeSite(ctx, s, old)
}

func (m *certificateManager) deleteCertificate(ctx context.Context, id string) error {
	path := certificatePath(m.files, id)
	_, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil && installed("nginx") {
		out, err := hostcmd.Run(ctx, 15*time.Second, "nginx", "-T")
		if err != nil || len(out) >= 512<<10 {
			return errors.New("无法确认 Nginx 是否使用这张证书，请检查 Nginx 配置后重试")
		}
		if strings.Contains(out, path) {
			return errors.New("Nginx 仍在使用这张证书，请先更换证书或关闭网站 HTTPS")
		}
	}
	return m.removeCertificate(ctx, id)
}

func (m *certificateManager) removeCertificate(ctx context.Context, id string) error {
	if err := os.Remove(certificatePath(m.files, id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	_, err := m.db.ExecContext(ctx, "DELETE FROM website_certificates WHERE id = ?", id)
	return err
}

func (m *certificateManager) run(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := m.sweep(ctx); err != nil && ctx.Err() == nil {
			log.Printf("检查网站证书失败：%v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-m.wake:
		}
	}
}

func (m *certificateManager) sweep(ctx context.Context) error {
	certs, err := m.certificates(ctx, " WHERE queued = 1 OR auto_renew = 1 OR pending != '' ORDER BY queued DESC, rowid")
	if err != nil {
		return err
	}
	for _, c := range certs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := m.processCertificate(ctx, c.ID); err != nil && ctx.Err() == nil {
			log.Printf("处理网站证书 %s 失败：%v", c.ID, err)
		}
	}
	return nil
}

func (c managedCertificate) due(leaf *x509.Certificate, now time.Time) (deploy, run bool) {
	deploy = c.Pending != "" && leaf != nil && c.Pending == leaf.SerialNumber.String()
	if c.Queued {
		return deploy, true
	}
	elapsed := now.Sub(time.Unix(c.LastAttempt, 0))
	if deploy {
		return true, elapsed >= reloadRetryDelay
	}
	run = c.AutoRenew && leaf != nil && elapsed >= renewRetryDelay &&
		leaf.NotAfter.Sub(now) <= leaf.NotAfter.Sub(leaf.NotBefore)/3
	return false, run
}

func (m *certificateManager) begin(ctx context.Context, id string) (*managedCertificate, bool, error) {
	m.writes.Lock()
	defer m.writes.Unlock()
	c, err := m.get(ctx, id)
	if err != nil {
		return nil, false, err
	}
	leaf, _ := readCertificate(certificatePath(m.files, c.ID))
	now := time.Now()
	deploy, run := c.due(leaf, now)
	if !run {
		return nil, false, nil
	}
	if _, err := m.db.ExecContext(ctx, "UPDATE website_certificates SET last_attempt = ? WHERE id = ?", now.Unix(), c.ID); err != nil {
		return nil, false, err
	}
	m.active.Store(&c)
	return &c, deploy, nil
}

func (m *certificateManager) processCertificate(ctx context.Context, id string) error {
	c, deploy, err := m.begin(ctx, id)
	if err != nil || c == nil {
		return err
	}
	defer m.active.Store(nil)

	var bundle []byte
	var leaf *x509.Certificate
	if !deploy {
		signing, cancel := context.WithTimeout(ctx, 6*time.Minute)
		bundle, leaf, err = m.obtain(signing, *c)
		cancel()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	m.writes.Lock()
	defer m.writes.Unlock()
	pending := c.Pending
	if !deploy {
		pending = ""
		if err == nil {
			serial := leaf.SerialNumber.String()
			// Record the serial before replacing the file so a restart can resume
			// deployment without requesting a second certificate.
			if _, err := m.db.ExecContext(ctx, "UPDATE website_certificates SET pending = ? WHERE id = ?", serial, id); err != nil {
				return err
			}
			err = replaceFile(certificatePath(m.files, id), bundle, false)
			if err == nil {
				pending = serial
			}
		}
	}
	if err == nil && pending != "" {
		if err = m.reloadBound(ctx, id); err == nil {
			pending = ""
		}
	}
	failure := ""
	if err != nil {
		failure = err.Error()
	}
	_, err = m.db.ExecContext(ctx, "UPDATE website_certificates SET queued = 0, pending = ?, failure = ? WHERE id = ?",
		pending, failure, id)
	return err
}

func (m *certificateManager) reloadBound(ctx context.Context, id string) error {
	if !installed("nginx") {
		return nil
	}
	sites, err := managedSites(false)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, s := range sites {
		bound := s.HTTPS && s.Certificate == id
		if s.Custom {
			// A custom body can reference a different certificate from the
			// saved form. Never regenerate it during renewal.
			f, err := readSiteFile(configPath(s.Domain), s.Domain)
			if err != nil {
				return err
			}
			bound = strings.Contains(configBody(f.data), certificatePath(m.files, id))
		}
		if bound && nginxState(ctx).Running {
			if err := checkAndReload(ctx, ""); err != nil {
				return fmt.Errorf("证书已签发，重载 Nginx 失败，%w", err)
			}
			break
		}
	}
	return nil
}
