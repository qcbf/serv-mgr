package services

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/go-acme/lego/v4/certcrypto"
	"github.com/go-acme/lego/v4/certificate"
	"github.com/go-acme/lego/v4/challenge/dns01"
	"github.com/go-acme/lego/v4/lego"
	"github.com/go-acme/lego/v4/providers/http/webroot"
	"github.com/go-acme/lego/v4/registration"
)

type acmeAccount struct {
	Key          []byte
	Registration *registration.Resource
	privateKey   *ecdsa.PrivateKey
}

func (a *acmeAccount) GetPrivateKey() crypto.PrivateKey        { return a.privateKey }
func (a *acmeAccount) GetRegistration() *registration.Resource { return a.Registration }
func (a *acmeAccount) GetEmail() string                        { return "" }

func saveACMEAccount(path string, a *acmeAccount, create bool) error {
	data, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return replaceFile(path, data, create)
}

func (m *certificateManager) acmeAccount() (*acmeAccount, string, error) {
	if err := os.MkdirAll(m.files, 0700); err != nil {
		return nil, "", err
	}
	info, err := os.Lstat(m.files)
	if err != nil {
		return nil, "", err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, "", fmt.Errorf("证书目录 %s 必须是权限为 0700 的目录", m.files)
	}
	path := filepath.Join(m.files, "acme-account.json")
	data, err := os.ReadFile(path)
	var a acmeAccount
	if err == nil {
		if err := json.Unmarshal(data, &a); err != nil {
			return nil, "", errors.New("无法读取 ACME 账号")
		}
		a.privateKey, err = x509.ParseECPrivateKey(a.Key)
		return &a, path, err
	}
	if !os.IsNotExist(err) {
		return nil, "", err
	}
	a.privateKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", err
	}
	a.Key, err = x509.MarshalECPrivateKey(a.privateKey)
	if err != nil {
		return nil, "", err
	}
	return &a, path, saveACMEAccount(path, &a, true)
}

func checkHTTPSites(ctx context.Context, domains []string) error {
	for _, domain := range domains {
		// HTTP verification only writes to the challenge directory. A site
		// with a custom configuration may still serve that directory.
		if _, err := readSiteFile(configPath(domain), domain); err != nil {
			return fmt.Errorf("%s 需要先在「网站列表」创建可管理的网站", domain)
		}
	}
	if !nginxState(ctx).Running {
		return errors.New("请先启动 Nginx，再使用 HTTP 验证")
	}
	return nil
}

type acmeTransport struct {
	ctx context.Context
	http.RoundTripper
}

func (t acmeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return t.RoundTripper.RoundTrip(r.WithContext(t.ctx))
}

func (t acmeTransport) CloseIdleConnections() {
	if pool, ok := t.RoundTripper.(interface{ CloseIdleConnections() }); ok {
		pool.CloseIdleConnections()
	}
}

func (m *certificateManager) obtain(ctx context.Context, c managedCertificate) ([]byte, *x509.Certificate, error) {
	account, accountPath, err := m.acmeAccount()
	if err != nil {
		return nil, nil, err
	}
	cfg := lego.NewConfig(account)
	defer cfg.HTTPClient.CloseIdleConnections()
	cfg.HTTPClient.Transport = acmeTransport{ctx: ctx, RoundTripper: cfg.HTTPClient.Transport}
	cfg.Certificate.KeyType = certcrypto.EC256
	cfg.Certificate.Timeout = 90 * time.Second
	client, err := lego.NewClient(cfg)
	if err != nil {
		return nil, nil, err
	}
	domains := strings.Fields(c.Domains)
	if c.Method == "dns" {
		dns, err := m.dnsAccount(ctx, c.DNSAccount)
		if err != nil {
			return nil, nil, err
		}
		solver, err := dns.solver()
		if err != nil {
			return nil, nil, err
		}
		err = client.Challenge.SetDNS01Provider(solver, dns01.WrapPreCheck(func(domain, fqdn, value string, next dns01.PreCheckFunc) (bool, error) {
			if err := ctx.Err(); err != nil {
				return true, err
			}
			return next(fqdn, value)
		}))
		if err != nil {
			return nil, nil, err
		}
	} else {
		if err := checkHTTPSites(ctx, domains); err != nil {
			return nil, nil, err
		}
		if err := os.MkdirAll(challenges, 0755); err != nil {
			return nil, nil, err
		}
		solver, err := webroot.NewHTTPProvider(challenges)
		if err != nil {
			return nil, nil, err
		}
		if err = client.Challenge.SetHTTP01Provider(solver); err != nil {
			return nil, nil, err
		}
	}
	if account.Registration == nil {
		account.Registration, err = client.Registration.Register(registration.RegisterOptions{TermsOfServiceAgreed: true})
		if err != nil {
			return nil, nil, fmt.Errorf("注册 Let's Encrypt 账号失败，%w", err)
		}
		if err = saveACMEAccount(accountPath, account, false); err != nil {
			return nil, nil, err
		}
	}
	result, err := client.Certificate.Obtain(certificate.ObtainRequest{Domains: domains, Bundle: true})
	if err != nil {
		return nil, nil, fmt.Errorf("Let's Encrypt 签发失败，%w", err)
	}
	pair, err := tls.X509KeyPair(result.Certificate, result.PrivateKey)
	if err != nil {
		return nil, nil, errors.New("签发的证书和私钥无法加载")
	}
	for _, domain := range domains {
		if !slices.Contains(pair.Leaf.DNSNames, domain) {
			return nil, nil, errors.New("签发的证书未覆盖所申请的域名")
		}
	}
	bundle := bytes.Join([][]byte{result.Certificate, result.PrivateKey}, []byte("\n"))
	return bundle, pair.Leaf, nil
}
