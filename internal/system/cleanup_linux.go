package system

import (
	"bufio"
	"compress/flate"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"serv-mgr/internal/httpx"
)

type cleanupInode struct{ Dev, Ino uint64 }

type cleanupEntry struct {
	Path, Kind                     string
	File                           cleanupInode
	Modified, Changed, Size, Bytes int64
}

func cleanupIdentity(st *unix.Stat_t) cleanupInode {
	return cleanupInode{uint64(st.Dev), uint64(st.Ino)}
}

func cleanupStat(p, kind string, st *unix.Stat_t) cleanupEntry {
	return cleanupEntry{p, kind, cleanupIdentity(st), st.Mtim.Nano(), st.Ctim.Nano(), st.Size, st.Blocks * 512}
}

func (j *cleanupJob) cutoff() int64 {
	return time.Unix(j.Started, 0).Add(-time.Duration(j.Days) * 24 * time.Hour).UnixNano()
}

func (e cleanupEntry) recent(st *unix.Stat_t, cutoff int64) bool {
	return e.Modified >= cutoff || ((e.Kind == "temp" || e.Kind == "cache") && st.Atim.Nano() >= cutoff)
}

// Take a fresh inventory both when offering a preview and before unlinking.
// Use device/inode rather than filenames (open log files may have been renamed).
func cleanupOpenFiles(ctx context.Context, j *cleanupJob) (map[cleanupInode]bool, error) {
	procs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	open := make(map[cleanupInode]bool)
	for _, p := range procs {
		if _, err := strconv.Atoi(p.Name()); err != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := "/proc/" + p.Name() + "/fd"
		f, err := os.Open(dir)
		if err != nil {
			if !os.IsNotExist(err) {
				j.warn(dir, err)
			}
			continue
		}
		for {
			names, err := f.Readdirnames(256)
			for _, name := range names {
				var st unix.Stat_t
				if unix.Fstatat(int(f.Fd()), name, &st, 0) == nil && st.Mode&unix.S_IFMT == unix.S_IFREG {
					open[cleanupIdentity(&st)] = true
				}
			}
			if err != nil || ctx.Err() != nil {
				if err != nil && err != io.EOF {
					j.warn(dir, err)
				}
				break
			}
		}
		f.Close()
	}
	return open, ctx.Err()
}

// Nested mounts may point at remote storage, container volumes or another
// view of the same files. Only enter local filesystems at designated roots.
func cleanupMounts() (map[string]bool, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	blocked := map[string]bool{}
	roots := cleanupRoots(nil)
	unescape := strings.NewReplacer("\\040", " ", "\\011", "\t", "\\012", "\n", "\\134", "\\")
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		left, right, ok := strings.Cut(lines.Text(), " - ")
		fields := strings.Fields(left)
		if !ok || len(fields) < 5 || fields[4] == "/" {
			continue
		}
		p := unescape.Replace(fields[4])
		fs, _, _ := strings.Cut(right, " ")
		switch fs {
		case "ext2", "ext3", "ext4", "xfs", "btrfs", "zfs", "f2fs", "tmpfs", "overlay":
			if (fields[3] == "/" || fs == "btrfs") && slices.ContainsFunc(roots, func(root string) bool {
				return root == p || strings.HasPrefix(root, p+"/")
			}) {
				continue
			}
		}
		blocked[p] = true
	}
	return blocked, lines.Err()
}

func onBlockedMount(blocked map[string]bool, p string) bool {
	for p != "/" {
		if blocked[p] {
			return true
		}
		p = path.Dir(p)
	}
	return false
}

func cleanupFolder(p string) (*os.File, error) {
	root, err := openFolder(p)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Open(".")
}

func largestSamples(list []cleanupSample, p string, n int64) []cleanupSample {
	const limit = 6
	if len(list) == limit && list[limit-1].Bytes >= n {
		return list
	}
	i := 0
	for i < len(list) && list[i].Bytes >= n {
		i++
	}
	list = slices.Insert(list, i, cleanupSample{p, n})
	return list[:min(len(list), limit)]
}

type cleanupScan struct {
	ctx      context.Context
	job      *cleanupJob
	cutoff   int64
	blocked  map[string]bool
	open     map[cleanupInode]bool
	manifest *gob.Encoder
	publish  func(cleanupProgress)
}

func (s *cleanupScan) visit(p string, st *unix.Stat_t) error {
	j := s.job
	j.Scanned++
	if j.Scanned%1024 == 0 {
		j.Location = path.Dir(p)
		s.publish(j.cleanupProgress)
	}
	if st.Nlink != 1 || st.Size <= 0 || st.Mode&(unix.S_ISUID|unix.S_ISGID) != 0 {
		return nil
	}
	kind, eligible := cleanupKind(p)
	if kind == "" || (j.Automatic && !slices.Contains(j.Categories, kind)) {
		return nil
	}
	entry := cleanupStat(p, kind, st)
	g := j.Groups[kind]
	if g == nil {
		g = &cleanupGroup{}
		j.Groups[kind] = g
	}
	g.Total += entry.Bytes
	if !eligible || entry.recent(st, s.cutoff) || s.open[entry.File] {
		g.Retained = largestSamples(g.Retained, p, entry.Bytes)
		return nil
	}
	if err := s.manifest.Encode(entry); err != nil {
		return fmt.Errorf("写入扫描清单失败 %w", err)
	}
	g.Count++
	g.Bytes += entry.Bytes
	g.Samples = largestSamples(g.Samples, p, entry.Bytes)
	j.Count++
	j.Bytes += entry.Bytes
	return nil
}

func (s *cleanupScan) walk(dir *os.File, p string, depth int) error {
	defer dir.Close()
	if depth > 96 {
		s.job.warn(p, errors.New("目录层级过深"))
		return nil
	}
	fd := int(dir.Fd())
	for {
		names, err := dir.Readdirnames(256)
		for _, name := range names {
			if err := s.ctx.Err(); err != nil {
				return err
			}
			full := p + "/" + name
			if len(full) > 4095 || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 || s.blocked[full] {
				continue
			}
			var st unix.Stat_t
			if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				if !os.IsNotExist(err) {
					s.job.warn(full, err)
				}
				continue
			}
			switch st.Mode & unix.S_IFMT {
			case unix.S_IFREG:
				if err := s.visit(full, &st); err != nil {
					return err
				}
			case unix.S_IFDIR:
				if skipCleanupDir(name) {
					continue
				}
				child, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
				if err != nil {
					s.job.warn(full, err)
					continue
				}
				if err := s.walk(os.NewFile(uintptr(child), full), full, depth+1); err != nil {
					return err
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				s.job.warn(p, err)
			}
			return nil
		}
	}
}

// Keep only counters and the largest examples in RAM. The private, unlinked
// manifest pins the exact preview even on hosts with millions of cache files.
func (m *cleanupManager) scan(ctx context.Context, j *cleanupJob) (*os.File, error) {
	open, err := cleanupOpenFiles(ctx, j)
	if err != nil {
		return nil, err
	}
	mounts, err := cleanupMounts()
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp("", "serv-mgr-cleanup-*")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, err
	}
	buf, err := flate.NewWriter(f, flate.BestSpeed)
	if err != nil {
		return f, err
	}
	s := cleanupScan{ctx: ctx, job: j, cutoff: j.cutoff(),
		blocked: mounts, open: open, manifest: gob.NewEncoder(buf), publish: m.publish}
	for _, p := range cleanupRoots(j.Categories) {
		if ctx.Err() != nil {
			return f, ctx.Err()
		}
		if onBlockedMount(mounts, p) {
			continue
		}
		dir, err := cleanupFolder(m.prefix + p)
		if err != nil {
			if !os.IsNotExist(err) && !errors.Is(err, unix.ENOTDIR) {
				j.warn(p, err)
			}
			continue
		}
		j.Location = p
		m.publish(j.cleanupProgress)
		if err := s.walk(dir, p, 0); err != nil {
			return f, err
		}
	}
	if err := buf.Close(); err != nil {
		return f, fmt.Errorf("写入扫描清单失败 %w", err)
	}
	return f, nil
}

// Open a separate file description so the download can stream without
// holding the job lock or changing the deletion worker's file offset.
func (m *cleanupManager) download(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("manifest")
	m.mu.Lock()
	if m.preview == nil || m.job.ID != id {
		m.mu.Unlock()
		httpx.Error(w, 409, "扫描结果已失效，请重新扫描")
		return
	}
	n := m.job.Count
	f, err := os.Open(fmt.Sprintf("/proc/self/fd/%d", m.preview.Fd()))
	m.mu.Unlock()
	if err != nil {
		httpx.Error(w, 500, "读取扫描清单失败")
		return
	}
	defer f.Close()
	reader := flate.NewReader(f)
	defer reader.Close()
	dec := gob.NewDecoder(reader)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="cleanup.txt"`)
	fmt.Fprintln(w, "类别\t磁盘占用（字节）\t最后修改时间\t文件路径")
	labels := map[string]string{}
	for _, c := range cleanupCategories {
		labels[c.ID] = c.Name
	}
	for i := 0; i < n && r.Context().Err() == nil; i++ {
		var e cleanupEntry
		if err := dec.Decode(&e); err != nil {
			fmt.Fprintln(w, "清单读取中断")
			return
		}
		if _, err := fmt.Fprintf(w, "%s\t%d\t%s\t%s\n", labels[e.Kind], e.Bytes, time.Unix(0, e.Modified).UTC().Format(time.RFC3339), e.Path); err != nil {
			return
		}
	}
}

func (m *cleanupManager) remove(ctx context.Context, j *cleanupJob, f *os.File) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	open, err := cleanupOpenFiles(ctx, j)
	if err != nil {
		return err
	}
	mounts, err := cleanupMounts()
	if err != nil {
		return err
	}
	reader := flate.NewReader(f)
	defer reader.Close()
	dec := gob.NewDecoder(reader)
	cutoff := j.cutoff()
	var parent *os.File
	defer func() {
		if parent != nil {
			parent.Close()
		}
	}()
	var last string
	for i := 0; i < j.Count; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var e cleanupEntry
		if err := dec.Decode(&e); err != nil {
			return fmt.Errorf("读取扫描清单失败 %w", err)
		}
		if !slices.Contains(j.Categories, e.Kind) {
			continue
		}
		dir := path.Dir(e.Path)
		if i%256 == 0 {
			j.Location = dir
			m.publish(j.cleanupProgress)
		}
		if last != dir {
			if parent != nil {
				parent.Close()
				parent = nil
			}
			last = dir
			if !onBlockedMount(mounts, dir) {
				parent, err = cleanupFolder(m.prefix + dir)
				if err != nil && !os.IsNotExist(err) {
					j.warn(dir, err)
				}
			}
		}
		if parent == nil || open[e.File] || mounts[e.Path] {
			j.Skipped++
			continue
		}
		name := path.Base(e.Path)
		fd := int(parent.Fd())
		var st unix.Stat_t
		err = unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
		if err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 ||
			cleanupStat(e.Path, e.Kind, &st) != e || e.recent(&st, cutoff) {
			if err != nil && !os.IsNotExist(err) {
				j.warn(e.Path, err)
			}
			j.Skipped++
			continue
		}
		if err = unix.Unlinkat(fd, name, 0); err != nil {
			j.warn(e.Path, err)
			j.Skipped++
			continue
		}
		j.Removed++
		j.Freed += e.Bytes
	}
	return nil
}
