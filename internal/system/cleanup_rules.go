package system

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

type cleanupCategory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Info string `json:"info"`
}

var cleanupCategories = []cleanupCategory{
	{"system", "系统日志", "/var/log 下的系统、服务、性能采样及安装日志归档"},
	{"web", "网站日志", "Nginx、Apache、Caddy 和 wwwlogs 的访问与错误日志归档"},
	{"journal", "系统日志 · Journal", "磁盘和运行时目录中已归档的 systemd 日志"},
	{"containers", "容器日志", "Docker JSON 和 Kubernetes Pod 的轮转日志"},
	{"apps", "应用日志", "部署目录、用户目录中的应用日志归档和 npm 调试日志"},
	{"packages", "软件包缓存", "APT、DNF、YUM、Zypper、Pacman 和 APK 下载的安装包"},
	{"build", "开发工具缓存", "用户目录下的 npm、pip、Go 编译及 Composer 下载缓存"},
	{"cache", "其他缓存", "长期未读写的 Nginx 代理缓存、字体缓存和缩略图"},
	{"temp", "临时文件", "/tmp、/var/tmp 中长期未读写的临时文件和构建残留"},
	{"crash", "崩溃转储", "systemd 核心转储和 /var/crash 下的崩溃报告"},
}

// Application trees are searched recursively, but only known log directories
// and specific rebuildable caches can produce candidates. No client paths.
func cleanupRoots(categories []string) []string {
	var roots []string
	add := func(ids string, paths ...string) {
		if len(categories) == 0 || slices.ContainsFunc(strings.Fields(ids), func(id string) bool { return slices.Contains(categories, id) }) {
			roots = append(roots, paths...)
		}
	}
	add("system web journal containers", "/var/log")
	add("journal", "/run/log/journal")
	add("containers", "/var/lib/docker/containers")
	add("packages", "/var/cache/apt/archives", "/var/cache/dnf", "/var/cache/yum", "/var/cache/zypp/packages",
		"/var/cache/pacman/pkg", "/var/cache/apk")
	add("crash", "/var/lib/systemd/coredump", "/var/crash")
	add("cache", "/var/cache/nginx", "/var/cache/fontconfig")
	add("temp", "/tmp", "/var/tmp")
	add("apps web build cache", "/root", "/home")
	add("apps web", "/opt", "/srv", "/usr/local", "/var/www", "/www", "/data", "/app", "/apps", "/var/opt", "/var/local",
		"/var/lib/jenkins/logs", "/var/lib/pm2/logs")
	return roots
}

func skipCleanupDir(name string) bool {
	switch strings.ToLower(name) {
	case ".git", ".svn", ".hg", ".ssh", ".gnupg", ".snapshots", ".snapshot", "lost+found",
		"backup", "backups", "bak", "node_modules", "overlay2", "volumes", "audit", "partial", ".trash", "trash":
		return true
	}
	return strings.HasPrefix(name, "systemd-private-")
}

var (
	protectedLog   = regexp.MustCompile("^(auth|secure|audit|btmp|wtmp|lastlog|faillog|tallylog|fail2ban|utmp|loginlog|pacct)([._-]|$)")
	compressedLog  = regexp.MustCompile("[.](gz|bz2|xz|zst|lz4|lzma|zip)$")
	logName        = regexp.MustCompile("([.]log|[._-](access|error)_log|^(syslog|messages|kern|debug|daemon|mail|maillog|cron|dmesg|boot|dpkg|alternatives|access|error|access_log|error_log|catalina[.]out|stdout|stderr))$")
	logSuffix      = regexp.MustCompile("([._-]([0-9]{1,5}|[0-9]{8}|[0-9]{4}[-.][0-9]{2}[-.][0-9]{2})([-_.t][0-9]{2}([-.:]?[0-9]{2}){0,2}z?)?|[.]old)$")
	datedLog       = regexp.MustCompile("(^|[._-])[0-9]{4}[-.]?[0-9]{2}[-.]?[0-9]{2}([t._-]+[0-9]{2}([-.:]?[0-9]{2}){0,2})?([.][0-9]+)?[.]log$")
	tomcatLog      = regexp.MustCompile("^(localhost_access_log|access_log)[.][0-9]{4}-[0-9]{2}-[0-9]{2}[.]txt$")
	samplingLog    = regexp.MustCompile("^/var/log/((sa|sysstat)/sar?([0-9]{2}|[0-9]{8})|atop/atop_[0-9]{8})([.](gz|xz|bz2|zst))?$")
	nginxCache     = regexp.MustCompile("^[0-9a-f]{32}$")
	fontCache      = regexp.MustCompile("^[0-9a-f]{32}-[a-z0-9_-]+[.]cache-[0-9]+$")
	thumbnail      = regexp.MustCompile("^/(root|home/[^/]+)/[.]cache/thumbnails/(normal|large|x-large|xx-large)/[0-9a-f]{32}[.]png$")
	journalArchive = regexp.MustCompile("^(system|user-[0-9]+)@[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{16}[.]journal$")
	containerLog   = regexp.MustCompile("^([0-9a-f]{64})-json[.]log([.][0-9]+([.]gz)?)?$")
	userCache      = regexp.MustCompile("^/(root|home/[^/]+)/(?:[.]npm/_cacache/(content-v[0-9]+|index-v[0-9]+)|[.]cache/(pip/(http|http-v2|wheels)|go-build/[0-9a-f]{2}|composer/files))/")
	npmLog         = regexp.MustCompile("^/(root|home/[^/]+)/[.]npm/_logs/[^/]+[.]log$")
	tempFile       = regexp.MustCompile("([.](tmp|temp)|^tmp[._-]?[a-z0-9]{6,})$")
	tempTree       = regexp.MustCompile("^/(var/)?tmp/(go-build[0-9]+|pip-(build|unpack|install|wheel|modern-metadata|build-tracker)-[^/]+|npm-[0-9]+-[^/]+)/")
)

// The boolean distinguishes archives from current logs. Current logs contribute
// to the disk usage display but never enter the deletion manifest.
func cleanupKind(p string) (string, bool) {
	name := strings.ToLower(path.Base(p))
	dir := path.Dir(p) + "/"
	switch {
	case strings.HasPrefix(p, "/var/cache/"):
		switch {
		case strings.HasPrefix(dir, "/var/cache/nginx/") && nginxCache.MatchString(name),
			dir == "/var/cache/fontconfig/" && fontCache.MatchString(name):
			return "cache", true
		case dir == "/var/cache/apt/archives/" && strings.HasSuffix(name, ".deb"),
			(strings.HasPrefix(dir, "/var/cache/dnf/") || strings.HasPrefix(dir, "/var/cache/yum/") || strings.HasPrefix(dir, "/var/cache/zypp/packages/")) && strings.HasSuffix(name, ".rpm"),
			dir == "/var/cache/pacman/pkg/" && (strings.HasSuffix(name, ".pkg.tar.zst") || strings.HasSuffix(name, ".pkg.tar.xz")),
			dir == "/var/cache/apk/" && strings.HasSuffix(name, ".apk"):
			return "packages", true
		}
	case strings.HasPrefix(p, "/var/lib/systemd/coredump/") && strings.HasPrefix(name, "core."),
		strings.HasPrefix(p, "/var/crash/") && (strings.HasSuffix(name, ".crash") || strings.HasSuffix(name, ".core") || name == "vmcore"):
		return "crash", true
	case strings.HasPrefix(p, "/tmp/") || strings.HasPrefix(p, "/var/tmp/"):
		if !strings.HasSuffix(name, ".lock") && !strings.HasSuffix(name, ".pid") && (tempFile.MatchString(name) || tempTree.MatchString(p)) {
			return "temp", true
		}
	case thumbnail.MatchString(p):
		return "cache", true
	case userCache.MatchString(p):
		if name != "lock" && !strings.HasSuffix(name, ".lock") {
			return "build", true
		}
	case npmLog.MatchString(p):
		return "apps", true
	case samplingLog.MatchString(p):
		return "system", true
	case strings.HasPrefix(p, "/var/log/journal/") || strings.HasPrefix(p, "/run/log/journal/"):
		if strings.HasSuffix(name, ".journal") {
			return "journal", journalArchive.MatchString(name)
		}
	case strings.HasPrefix(p, "/var/lib/docker/containers/"):
		if match := containerLog.FindStringSubmatch(name); match != nil && dir == "/var/lib/docker/containers/"+match[1]+"/" {
			return "containers", match[2] != ""
		}
	default:
		if protectedLog.MatchString(name) || strings.Contains(dir, "/audit/") {
			return "", false
		}
		kind := "apps"
		switch {
		case strings.HasPrefix(dir, "/var/log/pods/"), strings.HasPrefix(dir, "/var/log/containers/"):
			kind = "containers"
		case strings.HasPrefix(dir, "/var/log/nginx/"), strings.HasPrefix(dir, "/var/log/apache2/"),
			strings.HasPrefix(dir, "/var/log/httpd/"), strings.HasPrefix(dir, "/var/log/caddy/"),
			strings.Contains(dir, "/wwwlogs/"), strings.Contains(dir, "/nginx/logs/"), strings.Contains(dir, "/apache/logs/"):
			kind = "web"
		case strings.HasPrefix(dir, "/var/log/"):
			kind = "system"
		case !strings.Contains(dir, "/logs/") && !strings.Contains(dir, "/log/"):
			return "", false
		}
		stem := compressedLog.ReplaceAllString(name, "")
		if datedLog.MatchString(stem) || tomcatLog.MatchString(stem) {
			return kind, true
		}
		base := logSuffix.ReplaceAllString(stem, "")
		if logName.MatchString(base) {
			return kind, base != name
		}
	}
	return "", false
}
