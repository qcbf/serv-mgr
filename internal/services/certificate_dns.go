package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-acme/lego/v4/challenge"
	"github.com/go-acme/lego/v4/providers/dns/alidns"
	"github.com/go-acme/lego/v4/providers/dns/cloudflare"
	"github.com/go-acme/lego/v4/providers/dns/tencentcloud"
)

func (m *certificateManager) dnsAccount(ctx context.Context, id string) (dnsAccount, error) {
	var a dnsAccount
	err := m.db.QueryRowContext(ctx, "SELECT id, name, provider, api_key, api_secret FROM website_dns_accounts WHERE id = ?", id).
		Scan(&a.ID, &a.Name, &a.Provider, &a.Key, &a.Secret)
	if errors.Is(err, sql.ErrNoRows) {
		err = errors.New("DNS 账号不存在，请添加或选择另一个账号")
	}
	return a, err
}

func (m *certificateManager) validateDNSAccount(ctx context.Context, method, id string) error {
	if method != "dns" {
		if id != "" {
			return errors.New("HTTP 验证无需 DNS 账号")
		}
		return nil
	}
	if !validID(id) {
		return errors.New("请选择 DNS 账号")
	}
	_, err := m.dnsAccount(ctx, id)
	return err
}

func (m *certificateManager) changeDNSAccount(ctx context.Context, a certificateInput) error {
	if a.ID != "" && !validID(a.ID) {
		return errors.New("DNS 账号编号无效")
	}
	if a.Op == "delete-dns" {
		var used bool
		if err := m.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM website_certificates WHERE dns_account = ?)", a.ID).Scan(&used); err != nil {
			return err
		}
		if used {
			return errors.New("仍有证书使用此 DNS 账号，请先在「续签设置」中更换账号")
		}
		_, err := m.db.ExecContext(ctx, "DELETE FROM website_dns_accounts WHERE id = ?", a.ID)
		return err
	}

	row := dnsAccount{
		ID: a.ID, Provider: a.Provider, Name: strings.TrimSpace(a.Name),
		Key: strings.TrimSpace(a.Key), Secret: strings.TrimSpace(a.Secret),
	}
	if row.ID != "" {
		current, err := m.dnsAccount(ctx, row.ID)
		if err != nil {
			return err
		}
		row.Provider = current.Provider
		if row.Key == "" {
			row.Key = current.Key
		}
		if row.Secret == "" {
			row.Secret = current.Secret
		}
	}
	if row.Name == "" || utf8.RuneCountInString(row.Name) > 60 || strings.ContainsFunc(row.Name, unicode.IsControl) {
		return errors.New("请输入 1 至 60 个字符的 DNS 账号名称")
	}
	if row.Provider != "cloudflare" && row.Provider != "alidns" && row.Provider != "tencentcloud" {
		return errors.New("请选择 DNS 服务商")
	}
	if row.Provider == "cloudflare" {
		row.Key = ""
	}
	validCredential := func(value string) bool {
		return len(value) > 0 && len(value) <= 512 && !strings.ContainsFunc(value, func(r rune) bool {
			return r <= ' ' || r > '~'
		})
	}
	if !validCredential(row.Secret) || (row.Provider != "cloudflare" && !validCredential(row.Key)) {
		return errors.New("请填写有效的 DNS API 凭据")
	}
	var duplicate bool
	if err := m.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM website_dns_accounts WHERE name = ? AND id != ?)",
		row.Name, row.ID).Scan(&duplicate); err != nil {
		return err
	}
	if duplicate {
		return errors.New("DNS 账号名称已使用")
	}
	if row.ID == "" {
		_, err := m.db.ExecContext(ctx, `INSERT INTO website_dns_accounts (id, name, provider, api_key, api_secret)
			VALUES (?, ?, ?, ?, ?)`, newID(), row.Name, row.Provider, row.Key, row.Secret)
		return err
	}
	_, err := m.db.ExecContext(ctx, "UPDATE website_dns_accounts SET name = ?, api_key = ?, api_secret = ? WHERE id = ?",
		row.Name, row.Key, row.Secret, row.ID)
	return err
}

func (a dnsAccount) solver() (challenge.Provider, error) {
	var provider challenge.Provider
	var err error
	switch a.Provider {
	case "cloudflare":
		provider, err = cloudflare.NewDNSProviderConfig(&cloudflare.Config{
			AuthToken: a.Secret, ZoneToken: a.Secret, TTL: 120,
			HTTPClient: &http.Client{Timeout: 15 * time.Second},
		})
	case "alidns":
		provider, err = alidns.NewDNSProviderConfig(&alidns.Config{
			APIKey: a.Key, SecretKey: a.Secret, TTL: 600, HTTPTimeout: 15 * time.Second,
		})
	case "tencentcloud":
		provider, err = tencentcloud.NewDNSProviderConfig(&tencentcloud.Config{
			SecretID: a.Key, SecretKey: a.Secret, TTL: 600, HTTPTimeout: 15 * time.Second,
		})
	default:
		return nil, errors.New("此 DNS 服务商不可用")
	}
	if err != nil {
		return nil, errors.New("无法初始化 DNS 服务商，请检查账号凭据")
	}
	return dnsSolver{provider}, nil
}

// Some provider APIs attach request data to errors. Report the failed step
// without forwarding the provider's error to the certificate list or journal.
type dnsSolver struct{ challenge.Provider }

func (p dnsSolver) Present(domain, token, keyAuth string) error {
	if err := p.Provider.Present(domain, token, keyAuth); err != nil {
		return fmt.Errorf("无法为 %s 创建 DNS TXT 记录，请检查 DNS 账号权限、域名托管和网络连接", domain)
	}
	return nil
}

func (p dnsSolver) CleanUp(domain, token, keyAuth string) error {
	if err := p.Provider.CleanUp(domain, token, keyAuth); err != nil {
		return fmt.Errorf("无法清理 %s 的 ACME TXT 记录", domain)
	}
	return nil
}

func (dnsSolver) Timeout() (time.Duration, time.Duration) {
	return 3 * time.Minute, 3 * time.Second
}
