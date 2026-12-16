package services

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestSiteCleanupUsesCurrentStaticRoot(t *testing.T) {
	s := site{Domain: "demo.test", Kind: "static", Target: "/var/www/old"}
	generated, err := s.render()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ root, want string }{
		{"/var/www/old", "/var/www/old"},
		{`"/srv/www/new/"`, "/srv/www/new"},
		{"/srv/www/$host", ""},
	} {
		config := strings.Replace(string(generated), "root /var/www/old;", "root "+tc.root+";", 1)
		f, err := parseSiteFile([]byte(config), s.Domain)
		if err != nil {
			t.Fatal(err)
		}
		if got := f.cleanupDirectory(); got != tc.want {
			t.Errorf("cleanupDirectory with root %q = %q, want %q", tc.root, got, tc.want)
		}
	}
}

func TestSiteCleanupChecksSharedNginxPaths(t *testing.T) {
	refs, err := parseNginxFileReferences(`
http {
    server {
        root "/var/www/shared/nested";
        access_log /var/log/nginx/serv-mgr-demo.test.access.log;
        ssl_certificate /var/lib/serv-mgr-certs/shared.pem;
        location /files/ { alias /srv/downloads/; }
        location /dynamic/ { alias /srv/virtual/$host/; }
    }
}
`, "/var/lib/nginx")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		dir, shared bool
	}{
		{"/var/www/shared", true, true},
		{"/var/www/shared/nested/assets", true, true},
		{"/var/www/shared-other", true, false},
		{"/srv/downloads/site", true, true},
		{"/srv/virtual/demo.test", true, true},
		{"/var/log/nginx/serv-mgr-demo.test.access.log", false, true},
		{"/var/log/nginx/serv-mgr-demo.test.access.log.1", false, false},
		{"/var/lib/serv-mgr-certs/shared.pem", false, true},
	} {
		if got := nginxUsesPath(refs, tc.name, tc.dir); got != tc.shared {
			t.Errorf("nginxUsesPath(%q) = %v, want %v", tc.name, got, tc.shared)
		}
	}
}

func TestSiteCleanupRemovesOnlySiteLogs(t *testing.T) {
	dir := t.TempDir()
	const domain = "demo.test"
	for _, tc := range []struct {
		name   string
		remove bool
	}{
		{"serv-mgr-demo.test.access.log", false}, // referenced by another site
		{"serv-mgr-demo.test.access.log.1", true},
		{"serv-mgr-demo.test.error.log", true},
		{"serv-mgr-demo.test.error.log.2.gz", true},
		{"serv-mgr-demo.test.error.log-20261216.zst", true},
		{"serv-mgr-demo.test.access.log.other.test.access.log", false},
		{"access.log", false},
	} {
		if err := os.WriteFile(filepath.Join(dir, tc.name), nil, 0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, err := os.Stat(filepath.Join(dir, tc.name))
			if (tc.remove && !os.IsNotExist(err)) || (!tc.remove && err != nil) {
				t.Errorf("removal of %s, expected %v, got stat error %v", tc.name, tc.remove, err)
			}
		})
	}
	shared, err := purgeSiteLogs(dir, domain, []nginxFileReference{{name: filepath.Join(dir, "serv-mgr-demo.test.access.log")}})
	if err != nil || !shared {
		t.Fatal(shared, err)
	}
}

func TestSiteCleanupKeepsSharedAndActiveCertificates(t *testing.T) {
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
	const domain = "demo.test"
	add := func(domains string, bundle bool) string {
		t.Helper()
		id := newID()
		_, err := db.ExecContext(ctx, "INSERT INTO website_certificates (id, domains, method, dns_account, auto_renew) VALUES (?, ?, 'dns', '', 1)", id, domains)
		if err != nil {
			t.Fatal(err)
		}
		if bundle {
			if err := os.WriteFile(certificatePath(m.files, id), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	removed := add(domain, true)
	queued := add(domain, false)
	multi := add(domain+" other.test", true)
	referenced := add(domain, true)
	active := add(domain, false)
	m.active.Store(&managedCertificate{ID: active})
	refs := []nginxFileReference{{name: certificatePath(m.files, referenced)}}
	if shared, err := m.purgeSiteCertificates(ctx, domain, refs); !shared || err == nil {
		t.Fatalf("expected shared and active certificates, got %v, %v", shared, err)
	}
	if _, err := os.Stat(certificatePath(m.files, removed)); !os.IsNotExist(err) {
		t.Fatalf("exclusive bundle is still present: %v", err)
	}
	for _, id := range []string{removed, queued} {
		if _, err := m.get(ctx, id); err == nil {
			t.Fatal("exclusive certificate record is still present")
		}
	}
	for _, id := range []string{multi, referenced, active} {
		if _, err := m.get(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	m.active.Store(nil)
	if shared, err := m.purgeSiteCertificates(ctx, domain, refs); !shared || err != nil {
		t.Fatalf("certificate cleanup could not resume: %v, %v", shared, err)
	}
	if _, err := m.get(ctx, active); err == nil {
		t.Fatal("retry left the previously active certificate record")
	}
}

func TestSiteCleanupProtectsMountedTrees(t *testing.T) {
	const mounts = "20 1 0:12 / / rw - overlay none rw\n" +
		"21 20 8:1 / /srv/www rw - ext4 /dev/sda1 rw\n" +
		"22 21 8:1 /other-project /srv/www/demo.test/bind rw - ext4 /dev/sda1 rw\n" +
		"23 20 8:1 /www /mnt/public rw - ext4 /dev/sda1 rw\n"
	for _, tc := range []struct {
		directory string
		blocked   bool
	}{
		{"/srv/www", true},
		{"/srv/www/demo.test", true},
		{"/srv/www/other.test", false},
		{"/mnt/public/domain.test", true},
		{"/mnt/public-other/demo.test", false},
	} {
		if blocked, err := mountedSiteTree(strings.NewReader(mounts), tc.directory); err != nil || blocked != tc.blocked {
			t.Errorf("mountedSiteTree(%q) = %v, %v; want %v", tc.directory, blocked, err, tc.blocked)
		}
	}
}
