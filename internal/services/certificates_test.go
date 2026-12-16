package services

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCertificateNamesAndExistingSites(t *testing.T) {
	domains, err := certificateDomains("Example.COM., *.Example.com\napi.example.com，example.com", "dns")
	if err != nil || !slices.Equal(domains, []string{"example.com", "*.example.com", "api.example.com"}) {
		t.Fatal(domains, err)
	}
	for _, input := range []string{"*.example.com", "localhost", "https://example.com", "192.0.2.1", "bad/*.example.com"} {
		if _, err := certificateDomains(input, "http"); err == nil {
			t.Fatalf("accepted %q for HTTP verification", input)
		}
	}
	s := site{Domain: "example.com", Kind: "proxy", Target: "http://localhost:8080", HTTPS: true}
	conf, err := s.render()
	if err != nil || !strings.Contains(string(conf), "/etc/letsencrypt/live/serv-mgr-example.com/fullchain.pem") ||
		strings.Contains(string(conf), `"certificate"`) {
		t.Fatal("legacy Certbot rendering changed", err)
	}
	s.Certificate = newID()
	conf, err = s.render()
	if err != nil || strings.Count(string(conf), certificateDir+"/"+s.Certificate+".pem") != 2 {
		t.Fatal("HTTPS did not render the managed bundle", err)
	}
}

func TestMatchingCertificate(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m, err := newCertificateManager(ctx, db, &sync.Mutex{})
	if err != nil {
		t.Fatal(err)
	}
	m.files = t.TempDir()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	add := func(name string, notBefore, notAfter time.Time) string {
		t.Helper()
		id := newID()
		_, err := db.ExecContext(ctx, `INSERT INTO website_certificates (id, domains, method, dns_account, auto_renew)
			VALUES (?, ?, 'dns', '', 0)`, id, name)
		if err != nil {
			t.Fatal(err)
		}
		leaf := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name}, NotBefore: notBefore, NotAfter: notAfter}
		der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, pub, key)
		if err != nil {
			t.Fatal(err)
		}
		data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		if err := os.WriteFile(certificatePath(m.files, id), data, 0600); err != nil {
			t.Fatal(err)
		}
		return id
	}
	wildcard := add("*.example.test", now.Add(-time.Hour), now.Add(72*time.Hour))
	exact := add("api.example.test", now.Add(-time.Hour), now.Add(time.Hour))
	add("*.example.test", now.Add(-time.Hour), now.Add(48*time.Hour))
	add("api.example.test", now.Add(time.Hour), now.Add(96*time.Hour))
	add("expired.test", now.Add(-48*time.Hour), now.Add(-time.Hour))
	for _, tc := range []struct{ domain, want string }{
		{"api.example.test", exact},
		{"www.example.test", wildcard},
		{"example.test", ""},
		{"v1.api.example.test", ""},
		{"expired.test", ""},
	} {
		got, err := m.matchingCertificate(ctx, tc.domain)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("matchingCertificate(%q) = %q, %v; want %q", tc.domain, got, err, tc.want)
		}
	}
}

func TestDNSAccountReuseAndCredentialPrivacy(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	m, err := newCertificateManager(ctx, db, &sync.Mutex{})
	if err != nil {
		t.Fatal(err)
	}
	m.files = t.TempDir()
	if err := m.apply(ctx, certificateInput{Op: "save-dns", Name: "test", Provider: "alidns", Key: "access-id", Secret: "old-secret"}); err != nil {
		t.Fatal(err)
	}
	_, accounts, err := m.list(ctx)
	if err != nil || len(accounts) != 1 {
		t.Fatal(accounts, err)
	}
	id := accounts[0].ID
	if err := m.apply(ctx, certificateInput{Op: "save-dns", ID: id, Name: "updated", Secret: "new-secret"}); err != nil {
		t.Fatal(err)
	}
	account, err := m.dnsAccount(ctx, id)
	if err != nil || account.Key != "access-id" || account.Secret != "new-secret" || account.Provider != "alidns" {
		t.Fatal("credentials were not rotated correctly", err)
	}
	if data, err := json.Marshal(account); err != nil || strings.Contains(string(data), "access-id") || strings.Contains(string(data), "new-secret") {
		t.Fatal("DNS account response contains saved credentials", err)
	}
	if err := m.apply(ctx, certificateInput{Op: "request", Agree: true, Method: "dns", Domains: "*.example.com", DNSAccount: id, AutoRenew: true}); err != nil {
		t.Fatal(err)
	}
	certs, _, err := m.list(ctx)
	if err != nil || len(certs) != 1 || !certs[0].AutoRenew || !certs[0].Busy {
		t.Fatal(certs, err)
	}
	if err := m.apply(ctx, certificateInput{Op: "delete-dns", ID: id}); err == nil {
		t.Fatal("deleted a DNS account used by a queued certificate")
	}
}

func TestCertificateRenewalWindowAndPendingReload(t *testing.T) {
	now := time.Now()
	leaf := &x509.Certificate{NotBefore: now.Add(-60 * 24 * time.Hour), NotAfter: now.Add(30 * 24 * time.Hour), SerialNumber: big.NewInt(42)}
	c := managedCertificate{AutoRenew: true}
	if deploy, run := c.due(leaf, now); deploy || !run {
		t.Fatal("certificate in the renewal window should be renewed")
	}
	if _, run := c.due(leaf, now.Add(-time.Hour)); run {
		t.Fatal("certificate was renewed outside its renewal window")
	}
	c.LastAttempt = now.Add(-time.Hour).Unix()
	if _, run := c.due(leaf, now); run {
		t.Fatal("renewal retry ran before the delay")
	}
	c.Pending = "42"
	c.AutoRenew = false
	if deploy, run := c.due(leaf, now); !deploy || !run {
		t.Fatal("a signed certificate should be deployed even with auto-renew disabled")
	}
	c.Pending = "43"
	c.Queued = true
	if deploy, run := c.due(leaf, now); deploy || !run {
		t.Fatal("a queued order whose bundle was never saved should be reissued")
	}
}
