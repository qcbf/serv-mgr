package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"serv-mgr/internal/hostcmd"
)

const deletionSuffix = ".deleting"

func siteDeletionPath(domain string) string {
	return filepath.Join(configDir, "."+prefix+domain+".conf"+deletionSuffix)
}

func (m *certificateManager) deleteSite(ctx context.Context, a siteInput) ([]string, error) {
	name, saved := configPath(a.Domain), siteDeletionPath(a.Domain)
	f, err := readSiteFile(name, a.Domain)
	deleting := os.IsNotExist(err)
	if deleting {
		f, err = readSiteFile(saved, a.Domain)
	}
	if err != nil {
		return nil, err
	}
	if (f.custom() || a.Revision != "") && a.Revision != siteRevision(f.data) {
		return nil, errSiteChanged
	}

	var refs []nginxFileReference
	apply := func() error {
		if !a.Purge {
			return checkAndReload(ctx, "")
		}
		var err error
		refs, err = nginxFileReferences(ctx)
		if err != nil {
			return err
		}
		return hostcmd.Check(ctx, 15*time.Second, "nginx", "-s", "reload")
	}
	if deleting {
		if err := apply(); err != nil {
			return nil, err
		}
	} else {
		// Keep the verified configuration outside the include glob so a failed
		// or interrupted cleanup can resume without bringing the website back.
		if a.Purge {
			if err := replaceFile(saved, f.data, false); err != nil {
				return nil, err
			}
		}
		if err := commitConfig(name, f.data, nil, apply); err != nil {
			if a.Purge {
				if current, _ := os.ReadFile(name); bytes.Equal(current, f.data) {
					_ = os.Remove(saved)
				}
			}
			return nil, err
		}
	}

	var warnings []string
	if a.Purge {
		warnings, err = m.purgeSite(ctx, f, refs)
		if err != nil {
			details := append(warnings, err.Error())
			return nil, fmt.Errorf("网站已下线，可重试清理剩余数据。\n%s", strings.Join(details, "\n"))
		}
	}
	return warnings, removeSiteFile(saved)
}

func (f siteFile) cleanupDirectory() string {
	if f.Kind != "static" {
		return ""
	}
	if !f.custom() {
		return f.Target
	}
	_, server, err := siteTree(configBody(f.data), f.site)
	if err != nil {
		return ""
	}
	location, err := server.find("location /")
	if err != nil {
		return ""
	}
	for _, block := range []*directive{location, server} {
		if block == nil {
			continue
		}
		root, err := block.find("root")
		if err != nil || block.value("alias") != "" {
			return ""
		}
		if root != nil {
			dir := strings.TrimRight(strings.Trim(block.value("root"), "\"'"), "/")
			if staticRoot.MatchString(dir) && len(dir) <= 4095 {
				return dir
			}
			return ""
		}
	}
	return ""
}

func (m *certificateManager) purgeSite(ctx context.Context, f siteFile, refs []nginxFileReference) ([]string, error) {
	var warnings []string
	var failures []error
	if f.Kind == "static" {
		warning, err := m.purgeSiteDirectory(ctx, f.cleanupDirectory(), refs)
		if warning != "" {
			warnings = append(warnings, warning)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("清理网站目录失败，%w", err))
		}
	}

	logsShared, err := purgeSiteLogs(logDir, f.Domain, refs)
	if logsShared {
		warnings = append(warnings, "其他 Nginx 配置使用的日志已保留。")
	}
	if err != nil {
		failures = append(failures, fmt.Errorf("清理网站日志失败，%w", err))
	}

	certsShared, err := m.purgeSiteCertificates(ctx, f.Domain, refs)
	if err != nil {
		failures = append(failures, fmt.Errorf("清理面板证书失败，%w", err))
	}
	legacyShared, err := purgeSiteCertbot(ctx, f.Domain, refs)
	if err != nil {
		failures = append(failures, fmt.Errorf("清理 Certbot 证书失败，%w", err))
	}
	if certsShared || legacyShared {
		warnings = append(warnings, "其他域名或 Nginx 配置使用的证书已保留。")
	}
	return warnings, errors.Join(failures...)
}

func (m *certificateManager) purgeSiteDirectory(ctx context.Context, dir string, refs []nginxFileReference) (string, error) {
	if dir == "" {
		return "无法确认静态网站目录，已保留目录。", nil
	}
	if nginxUsesPath(refs, dir, true) {
		return "其他 Nginx 配置使用的目录已保留。" + dir, nil
	}
	var databasePath string
	if err := m.db.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&databasePath); err != nil {
		return "", err
	}
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	if protectedSiteDirectory(dir) || pathWithin(executable, dir) || (databasePath != "" && pathWithin(databasePath, dir)) {
		return "系统或面板使用的目录已保留。" + dir, nil
	}
	if err := removeSiteTree(dir); errors.Is(err, errUnsafeSiteTree) {
		return "符号链接、挂载点或非目录路径已保留。" + dir, nil
	} else {
		return "", err
	}
}

func protectedSiteDirectory(dir string) bool {
	switch strings.Split(dir, "/")[1] {
	case "var":
		return !strings.HasPrefix(dir, "/var/www/")
	case "usr":
		return !strings.HasPrefix(dir, "/usr/local/www/")
	case "home":
		return strings.Count(dir, "/") < 3
	case "bin", "boot", "dev", "etc", "lib", "lib32", "lib64", "libx32", "nix", "proc", "root", "run", "sbin", "snap", "sys":
		return true
	}
	return dir == "/srv/www" || dir == "/www/wwwroot"
}

func purgeSiteLogs(directory, domain string, refs []nginxFileReference) (bool, error) {
	entries, err := os.ReadDir(directory)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	pattern := regexp.MustCompile("^" + regexp.QuoteMeta(prefix+domain) +
		"\\.(?:access|error)\\.log(?:[.-][0-9]+(?:[-_][0-9]+)*|\\.old)?(?:\\.(?:gz|xz|bz2|zst|zip))?$")
	var shared bool
	var failures []error
	for _, entry := range entries {
		if !pattern.MatchString(entry.Name()) {
			continue
		}
		name := filepath.Join(directory, entry.Name())
		if entry.IsDir() || nginxUsesPath(refs, name, false) {
			shared = true
			continue
		}
		if err := removeSiteFile(name); err != nil {
			failures = append(failures, err)
		}
	}
	return shared, errors.Join(failures...)
}

func (m *certificateManager) purgeSiteCertificates(ctx context.Context, domain string, refs []nginxFileReference) (bool, error) {
	certs, err := m.certificates(ctx, "")
	if err != nil {
		return false, err
	}
	active := m.active.Load()
	var shared bool
	var failures []error
	for _, c := range certs {
		domains := strings.Fields(c.Domains)
		if !slices.Contains(domains, domain) {
			continue
		}
		if len(domains) != 1 || !validID(c.ID) || nginxUsesPath(refs, certificatePath(m.files, c.ID), false) {
			shared = true
			continue
		}
		if active != nil && active.ID == c.ID {
			failures = append(failures, errors.New("证书操作正在执行，请稍后重试"))
			continue
		}
		if err := m.removeCertificate(ctx, c.ID); err != nil {
			failures = append(failures, err)
		}
	}
	return shared, errors.Join(failures...)
}

func purgeSiteCertbot(ctx context.Context, domain string, refs []nginxFileReference) (bool, error) {
	name := prefix + domain
	renewal := path.Join(certbotDir, "renewal", name+".conf")
	live := path.Join(certbotDir, "live", name)
	archive := path.Join(certbotDir, "archive", name)
	if nginxUsesPath(refs, live, true) || nginxUsesPath(refs, archive, true) || nginxUsesPath(refs, renewal, false) {
		return true, nil
	}
	if cert, err := readCertificate(path.Join(live, "cert.pem")); err == nil &&
		(len(cert.DNSNames) != 1 || cert.VerifyHostname(domain) != nil) {
		return true, nil
	}
	if _, err := os.Lstat(renewal); err == nil && installed("certbot") {
		if err := hostcmd.Check(ctx, time.Minute, "certbot", "delete", "--non-interactive", "--cert-name", name); err != nil {
			return false, err
		}
	} else if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	// A removed Certbot installation can leave an orphaned lineage.
	return false, errors.Join(removeSiteTree(live), removeSiteTree(archive), removeSiteFile(renewal))
}

func removeSiteFile(name string) error {
	err := os.Remove(name)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func pathWithin(name, directory string) bool {
	return name == directory || strings.HasPrefix(name, strings.TrimSuffix(directory, "/")+"/")
}

type nginxFileReference struct {
	name      string
	directory bool
}

func nginxUsesPath(refs []nginxFileReference, name string, directory bool) bool {
	for _, ref := range refs {
		if ref.name == name || (directory && pathWithin(ref.name, name)) ||
			(ref.directory && pathWithin(name, ref.name)) {
			return true
		}
	}
	return false
}

func nginxFileReferences(ctx context.Context) ([]nginxFileReference, error) {
	dump, err := hostcmd.Run(ctx, 15*time.Second, "nginx", "-T")
	start := strings.Index(dump, "# configuration file ")
	if err != nil || start < 0 || len(dump) >= 512<<10 {
		return nil, errors.New("无法核对剩余 Nginx 配置，请检查配置后重试")
	}
	version, err := hostcmd.Run(ctx, 5*time.Second, "nginx", "-V")
	if err != nil {
		return nil, err
	}
	nginxPrefix := "/usr/local/nginx"
	for _, arg := range strings.Fields(version) {
		if p, ok := strings.CutPrefix(arg, "--prefix="); ok && path.IsAbs(p) {
			nginxPrefix = p
			break
		}
	}
	return parseNginxFileReferences(dump[start:], nginxPrefix)
}

func parseNginxFileReferences(dump, nginxPrefix string) ([]nginxFileReference, error) {
	tree, err := parseNginx(dump)
	if err != nil {
		return nil, err
	}
	refs := []nginxFileReference{{name: path.Join(nginxPrefix, "html"), directory: true}}
	var visit func(*directive)
	visit = func(d *directive) {
		for _, child := range d.children {
			visit(child)
		}
		if d.block || len(d.words) < 2 {
			return
		}
		var directory bool
		switch d.words[0] {
		case "root", "alias", "proxy_cache_path":
			directory = true
		case "access_log", "error_log", "include", "auth_basic_user_file",
			"ssl_certificate", "ssl_certificate_key", "ssl_trusted_certificate", "ssl_client_certificate",
			"proxy_ssl_certificate", "proxy_ssl_certificate_key", "proxy_ssl_trusted_certificate":
		default:
			return
		}
		name := strings.Trim(d.words[1], "\"'")
		if name == "off" || name == "stderr" || (!path.IsAbs(name) && strings.Contains(name, ":")) {
			return
		}
		if !path.IsAbs(name) {
			name = path.Join(nginxPrefix, name)
		}
		if i := strings.IndexAny(name, "$*?["); i >= 0 {
			name, directory = path.Dir(name[:i]), true
		}
		refs = append(refs, nginxFileReference{path.Clean(name), directory})
		if resolved, err := filepath.EvalSymlinks(name); err == nil && resolved != name {
			refs = append(refs, nginxFileReference{resolved, directory})
		}
	}
	visit(tree)
	return refs, nil
}
