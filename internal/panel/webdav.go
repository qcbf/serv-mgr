package panel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/net/webdav"
	"serv-mgr/internal/httpx"
)

const (
	webDAVPath      = "/webdav"
	webDAVDirectory = "webdav"
	webDAVUser      = "webdav"
	webDAVListen    = "127.0.0.1:19801"
)

// webDAVAccount contains the immutable serving state for one account. A new
// value is installed when an account changes, so requests already in flight
// keep using the old, valid handler until they complete.
type webDAVAccount struct {
	id       int64
	username string
	path     string
	hash     []byte
	handler  *webdav.Handler

	auth            [32]byte
	hashFingerprint [32]byte
	until           time.Time
}

func passwordMatches(hash []byte, password string) bool {
	if digest, prefixed := bytes.CutPrefix(hash, []byte(prehash)); prefixed {
		return bcrypt.CompareHashAndPassword(digest, passwordDigest(password)) == nil
	}
	return len(password) <= 72 && bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
}

func (a *App) initWebDAV() error {
	a.webdavRoot = a.config.WebDAVPath
	return a.loadWebDAVCredentials(filepath.Dir(a.initial))
}

func newWebDAVHandler(root string) *webdav.Handler {
	return &webdav.Handler{
		Prefix:     webDAVPath,
		FileSystem: webDAVFileSystem{path: root},
		LockSystem: webdav.NewMemLS(),
	}
}

func normalizeWebDAVListen(value string) string {
	value = strings.TrimSpace(value)
	for _, suffix := range []string{webDAVPath + "/", webDAVPath} {
		if strings.HasSuffix(value, suffix) {
			return strings.TrimSuffix(value, suffix)
		}
	}
	return value
}

func webDAVListenDisplay(value string) string {
	return strings.TrimSuffix(value, "/") + webDAVPath
}

func ensureWebDAVDirectory(root string) error {
	if !validWebDAVPath(root) {
		return errors.New("WebDAV 路径无效")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	info, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("WebDAV 路径不是目录")
	}
	return nil
}

func (a *App) loadWebDAVCredentials(dir string) error {
	if _, err := a.db.Exec(`CREATE TABLE IF NOT EXISTS panel_webdav (
 id INTEGER PRIMARY KEY CHECK(id=1), hash BLOB NOT NULL
 )`); err != nil {
		return err
	}
	if _, err := a.db.Exec(`CREATE TABLE IF NOT EXISTS panel_webdav_users (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 username TEXT NOT NULL UNIQUE,
 path TEXT NOT NULL,
 hash BLOB NOT NULL
 )`); err != nil {
		return err
	}
	a.webdavPasswordFile = filepath.Join(dir, "webdav-password")

	var legacyHash []byte
	legacyErr := a.db.QueryRow("SELECT hash FROM panel_webdav WHERE id=1").Scan(&legacyHash)
	if legacyErr != nil && !errors.Is(legacyErr, sql.ErrNoRows) {
		return legacyErr
	}
	var count int
	if err := a.db.QueryRow("SELECT COUNT(*) FROM panel_webdav_users").Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		if len(legacyHash) == 0 {
			password := secret()
			var err error
			legacyHash, err = passwordHash(password)
			if err != nil {
				return err
			}
			if err := writeWebDAVPassword(a.webdavPasswordFile, password); err != nil {
				return err
			}
			a.WebDAVGenerated = true
		}
		if !validWebDAVUser(a.config.WebDAVUser) {
			return errors.New("WebDAV 用户名无效")
		}
		if err := ensureWebDAVDirectory(a.config.WebDAVPath); err != nil {
			return err
		}
		if _, err := a.db.Exec("INSERT INTO panel_webdav_users(username,path,hash) VALUES(?,?,?)", a.config.WebDAVUser, a.config.WebDAVPath, legacyHash); err != nil {
			return err
		}
	}

	rows, err := a.db.Query("SELECT id,username,path,hash FROM panel_webdav_users ORDER BY id")
	if err != nil {
		return err
	}
	defer rows.Close()
	users := make(map[int64]*webDAVAccount)
	byName := make(map[string]*webDAVAccount)
	for rows.Next() {
		var id int64
		var username, root string
		var hash []byte
		if err := rows.Scan(&id, &username, &root, &hash); err != nil {
			return err
		}
		if id <= 0 || !validWebDAVUser(username) || !validWebDAVPath(root) || len(hash) == 0 {
			return errors.New("WebDAV 账户配置无效")
		}
		if _, exists := byName[username]; exists {
			return errors.New("WebDAV 用户名重复")
		}
		if err := ensureWebDAVDirectory(root); err != nil {
			return err
		}
		user := &webDAVAccount{id: id, username: username, path: root, hash: append([]byte(nil), hash...), handler: newWebDAVHandler(root)}
		users[id], byName[username] = user, user
	}
	if err := rows.Err(); err != nil {
		return err
	}
	first := firstWebDAVUser(users)
	if first == nil {
		return errors.New("WebDAV 至少需要一个账户")
	}
	if _, err := a.db.Exec(`INSERT INTO panel_webdav(id,hash) VALUES(1,?)
 ON CONFLICT(id) DO UPDATE SET hash=excluded.hash`, first.hash); err != nil {
		return err
	}
	// WebDAVPath and WebDAVUser remain as compatibility aliases for the first
	// account and for older clients that still submit the single-user payload.
	if a.config.WebDAVPath != first.path || a.config.WebDAVUser != first.username {
		a.config.WebDAVPath, a.config.WebDAVUser = first.path, first.username
		data, _ := json.Marshal(a.config)
		if _, err := a.db.Exec("UPDATE panel SET config=? WHERE id=1", data); err != nil {
			return err
		}
	}
	a.webdavUsers, a.webdavUsersByName = users, byName
	a.webdavRoot = first.path
	a.webdavHandler = first.handler
	a.webdavPasswordHash = append([]byte(nil), first.hash...)
	return nil
}

func writeWebDAVPassword(file, password string) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if err = f.Chmod(0600); err == nil {
		_, err = fmt.Fprintln(f, password)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func firstWebDAVUser(users map[int64]*webDAVAccount) *webDAVAccount {
	var first *webDAVAccount
	for _, user := range users {
		if first == nil || user.id < first.id {
			first = user
		}
	}
	return first
}

func cloneWebDAVUsers(users map[int64]*webDAVAccount) map[int64]*webDAVAccount {
	next := make(map[int64]*webDAVAccount, len(users))
	for id, user := range users {
		next[id] = user
	}
	return next
}

func webDAVUsersByUsername(users map[int64]*webDAVAccount) map[string]*webDAVAccount {
	byName := make(map[string]*webDAVAccount, len(users))
	for _, user := range users {
		byName[user.username] = user
	}
	return byName
}

func (a *App) applyWebDAVUsersLocked(users map[int64]*webDAVAccount, cfg Config) {
	a.webdavUsers = users
	a.webdavUsersByName = webDAVUsersByUsername(users)
	a.config = cfg
	a.webdavAuth = [32]byte{}
	a.webdavHash = [32]byte{}
	a.webdavUntil = time.Time{}
	first := firstWebDAVUser(users)
	if first == nil {
		a.webdavRoot, a.webdavHandler, a.webdavPasswordHash = "", nil, nil
		return
	}
	a.webdavRoot = first.path
	a.webdavHandler = first.handler
	a.webdavPasswordHash = append([]byte(nil), first.hash...)
}

func writeWebDAVConfigLocked(tx *sql.Tx, cfg Config, users map[int64]*webDAVAccount) (Config, error) {
	first := firstWebDAVUser(users)
	if first == nil {
		return cfg, errors.New("WebDAV 至少需要一个账户")
	}
	cfg.WebDAVPath, cfg.WebDAVUser = first.path, first.username
	if !cfg.valid() {
		return cfg, errors.New("WebDAV 配置无效")
	}
	data, _ := json.Marshal(cfg)
	if _, err := tx.Exec("UPDATE panel SET config=? WHERE id=1", data); err != nil {
		return cfg, err
	}
	if _, err := tx.Exec(`INSERT INTO panel_webdav(id,hash) VALUES(1,?)
 ON CONFLICT(id) DO UPDATE SET hash=excluded.hash`, first.hash); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// webDAVFileSystem opens the configured root for each operation. os.Root
// keeps all path resolution below that directory, including when a symlink is
// encountered inside it.
type webDAVFileSystem struct {
	path string
}

func webDAVName(name string) (string, bool) {
	if strings.ContainsRune(name, '\x00') {
		return "", false
	}
	name = path.Clean("/" + name)
	if name == "/" {
		return ".", true
	}
	return strings.TrimPrefix(name, "/"), true
}

func (fs webDAVFileSystem) OpenFile(_ context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	name, ok := webDAVName(name)
	if !ok {
		return nil, os.ErrNotExist
	}
	root, err := os.OpenRoot(fs.path)
	if err != nil {
		return nil, err
	}
	f, err := root.OpenFile(name, flag, perm.Perm())
	_ = root.Close()
	return f, err
}

func (fs webDAVFileSystem) Mkdir(_ context.Context, name string, perm os.FileMode) error {
	name, ok := webDAVName(name)
	if !ok {
		return os.ErrNotExist
	}
	root, err := os.OpenRoot(fs.path)
	if err != nil {
		return err
	}
	err = root.Mkdir(name, perm.Perm())
	_ = root.Close()
	return err
}

func (fs webDAVFileSystem) RemoveAll(_ context.Context, name string) error {
	name, ok := webDAVName(name)
	if !ok {
		return os.ErrNotExist
	}
	if name == "." {
		return os.ErrInvalid
	}
	root, err := os.OpenRoot(fs.path)
	if err != nil {
		return err
	}
	err = root.RemoveAll(name)
	_ = root.Close()
	return err
}

func (fs webDAVFileSystem) Rename(_ context.Context, oldName, newName string) error {
	oldName, oldOK := webDAVName(oldName)
	newName, newOK := webDAVName(newName)
	if !oldOK || !newOK {
		return os.ErrNotExist
	}
	if oldName == "." || newName == "." {
		return os.ErrInvalid
	}
	root, err := os.OpenRoot(fs.path)
	if err != nil {
		return err
	}
	err = root.Rename(oldName, newName)
	_ = root.Close()
	return err
}

func (fs webDAVFileSystem) Stat(_ context.Context, name string) (os.FileInfo, error) {
	name, ok := webDAVName(name)
	if !ok {
		return nil, os.ErrNotExist
	}
	root, err := os.OpenRoot(fs.path)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(name)
	_ = root.Close()
	return info, err
}

func isWebDAVPath(path string) bool {
	return path == webDAVPath || strings.HasPrefix(path, webDAVPath+"/")
}

func (a *App) webdavAuthenticate(ctx context.Context, user, password string) (*webDAVAccount, bool) {
	credential := sha256.Sum256([]byte(user + "\x00" + password))
	now := time.Now()
	a.mu.Lock()
	if !a.config.WebDAVEnabled {
		a.mu.Unlock()
		return nil, false
	}
	candidate := a.webdavUsersByName[user]
	if candidate == nil {
		a.mu.Unlock()
		return nil, false
	}
	hash := append([]byte(nil), candidate.hash...)
	hashFingerprint := sha256.Sum256(hash)
	if candidate.until.After(now) && candidate.auth == credential && candidate.hashFingerprint == hashFingerprint {
		a.mu.Unlock()
		return candidate, true
	}
	a.mu.Unlock()
	if a.checks != nil {
		select {
		case a.checks <- struct{}{}:
			defer func() { <-a.checks }()
		case <-ctx.Done():
			return nil, false
		}
	}
	if !passwordMatches(hash, password) {
		return nil, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	current := a.webdavUsersByName[user]
	if !a.config.WebDAVEnabled || current != candidate || !bytes.Equal(hash, current.hash) {
		return nil, false
	}
	current.auth = credential
	current.hashFingerprint = sha256.Sum256(current.hash)
	current.until = now.Add(5 * time.Minute)
	return current, true
}

func (a *App) webdavPasswordOK(ctx context.Context, user, password string) bool {
	_, ok := a.webdavAuthenticate(ctx, user, password)
	return ok
}

func (a *App) serveWebDAV(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	enabled := a.config.WebDAVEnabled
	a.mu.Unlock()
	if !enabled {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Vary", "Authorization")
	username, password, ok := r.BasicAuth()
	var user *webDAVAccount
	if ok {
		user, ok = a.webdavAuthenticate(r.Context(), username, password)
	}
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="ServMgr WebDAV", charset="UTF-8"`)
		http.Error(w, "需要 WebDAV 登录", http.StatusUnauthorized)
		return
	}
	if user == nil || user.handler == nil {
		http.Error(w, "WebDAV 未就绪", http.StatusServiceUnavailable)
		return
	}
	user.handler.ServeHTTP(w, r)
}

// WebDAVHandler serves the dedicated WebDAV listener. The panel handler keeps
// the same route for compatibility with existing reverse-proxy configurations.
func (a *App) WebDAVHandler() http.Handler {
	return http.HandlerFunc(a.serveWebDAV)
}

func webDAVUserInfo(user *webDAVAccount) map[string]any {
	return map[string]any{
		"id":          user.id,
		"username":    user.username,
		"path":        user.path,
		"passwordSet": len(user.hash) > 0,
		"writable":    true,
		"lock":        true,
	}
}

func (a *App) webdavInfo(w http.ResponseWriter, _ *http.Request) {
	a.webdavInfoWithPath(w, nil)
}

func (a *App) webdavInfoWithPath(w http.ResponseWriter, pathRemoved *bool) {
	a.mu.Lock()
	cfg, file := a.config, a.webdavPasswordFile
	users := make([]*webDAVAccount, 0, len(a.webdavUsers))
	for _, user := range a.webdavUsers {
		users = append(users, user)
	}
	a.mu.Unlock()
	sort.Slice(users, func(i, j int) bool { return users[i].id < users[j].id })
	items := make([]map[string]any, 0, len(users))
	userMap := make(map[int64]*webDAVAccount, len(users))
	for _, user := range users {
		items = append(items, webDAVUserInfo(user))
		userMap[user.id] = user
	}
	first := firstWebDAVUser(userMap)
	initial := false
	if file != "" {
		_, err := os.Stat(file)
		initial = err == nil
	}
	passwordFile := ""
	if initial {
		passwordFile = file
	}
	passwordSet := first != nil && len(first.hash) > 0
	pathValue, username := cfg.WebDAVPath, cfg.WebDAVUser
	if first != nil {
		pathValue, username = first.path, first.username
	}
	result := map[string]any{
		"url":          webDAVPath + "/",
		"enabled":      cfg.WebDAVEnabled,
		"username":     username,
		"path":         pathValue,
		"listen":       webDAVListenDisplay(cfg.WebDAVListen),
		"passwordSet":  passwordSet,
		"passwordFile": passwordFile,
		"initial":      initial,
		"writable":     true,
		"lock":         true,
		"users":        items,
	}
	if pathRemoved != nil {
		result["pathRemoved"] = *pathRemoved
	}
	httpx.JSON(w, result)
}

type webDAVChange struct {
	Enabled  *bool  `json:"enabled"`
	Path     string `json:"path"`
	Username string `json:"username"`
	Password string `json:"password"`
	Listen   string `json:"listen"`
}

func (a *App) updateWebDAV(w http.ResponseWriter, r *http.Request) {
	var in webDAVChange
	if !httpx.Decode(w, r, &in) {
		return
	}
	pathInput := strings.TrimSpace(in.Path)
	usernameInput := strings.TrimSpace(in.Username)
	legacyUpdate := pathInput != "" || usernameInput != "" || in.Password != ""
	listen := strings.TrimSpace(in.Listen)
	if listen != "" {
		listen = normalizeWebDAVListen(listen)
		if !validWebDAVListen(listen) {
			httpx.Error(w, 400, "请填写有效的 WebDAV 监听地址")
			return
		}
	}

	a.mu.Lock()
	currentFirst := firstWebDAVUser(a.webdavUsers)
	a.mu.Unlock()
	if currentFirst == nil {
		httpx.Error(w, 400, "WebDAV 至少需要一个账户")
		return
	}
	pathValue, username := currentFirst.path, currentFirst.username
	if pathInput != "" {
		pathValue = filepath.Clean(pathInput)
	}
	if usernameInput != "" {
		username = usernameInput
	}
	if legacyUpdate {
		if !validWebDAVPath(pathValue) || !validWebDAVUser(username) {
			httpx.Error(w, 400, "请填写有效的 WebDAV 共享目录和用户名")
			return
		}
		if err := ensureWebDAVDirectory(pathValue); err != nil {
			httpx.Error(w, 400, "无法创建 WebDAV 共享目录")
			return
		}
	}
	passwordChanged := legacyUpdate && in.Password != ""
	var nextHash []byte
	if passwordChanged {
		var err error
		nextHash, err = passwordHash(in.Password)
		if err != nil {
			httpx.Error(w, 500, "无法生成 WebDAV 密码摘要")
			return
		}
	}

	a.mu.Lock()
	currentFirst = firstWebDAVUser(a.webdavUsers)
	if currentFirst == nil {
		a.mu.Unlock()
		httpx.Error(w, 400, "WebDAV 至少需要一个账户")
		return
	}
	nextUsers := cloneWebDAVUsers(a.webdavUsers)
	if legacyUpdate {
		if existing := a.webdavUsersByName[username]; existing != nil && existing.id != currentFirst.id {
			a.mu.Unlock()
			httpx.Error(w, 400, "WebDAV 用户名已存在")
			return
		}
		if !passwordChanged {
			nextHash = append([]byte(nil), currentFirst.hash...)
			if len(nextHash) == 0 {
				a.mu.Unlock()
				httpx.Error(w, 400, "当前没有可沿用的 WebDAV 密码，请填写新密码")
				return
			}
		}
		nextUsers[currentFirst.id] = &webDAVAccount{id: currentFirst.id, username: username, path: pathValue, hash: nextHash, handler: newWebDAVHandler(pathValue)}
	}
	cfg := a.config
	if in.Enabled != nil {
		cfg.WebDAVEnabled = *in.Enabled
	}
	if listen != "" {
		cfg.WebDAVListen = listen
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		a.mu.Unlock()
		httpx.Error(w, 500, "无法保存 WebDAV 设置")
		return
	}
	if legacyUpdate {
		if _, err = tx.Exec("UPDATE panel_webdav_users SET username=?,path=?,hash=? WHERE id=?", username, pathValue, nextHash, currentFirst.id); err != nil {
			_ = tx.Rollback()
			a.mu.Unlock()
			httpx.Error(w, 500, "无法保存 WebDAV 设置")
			return
		}
	}
	cfg, err = writeWebDAVConfigLocked(tx, cfg, nextUsers)
	if err != nil {
		_ = tx.Rollback()
		a.mu.Unlock()
		httpx.Error(w, 500, "无法保存 WebDAV 设置")
		return
	}
	if err = tx.Commit(); err != nil {
		a.mu.Unlock()
		httpx.Error(w, 500, "无法保存 WebDAV 设置")
		return
	}
	passwordFile := a.webdavPasswordFile
	a.applyWebDAVUsersLocked(nextUsers, cfg)
	if passwordChanged {
		_ = os.Remove(passwordFile)
	}
	a.mu.Unlock()
	a.webdavInfo(w, r)
}

type webDAVUserChange struct {
	Action     string `json:"action"`
	ID         int64  `json:"id"`
	Path       string `json:"path"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	DeletePath *bool  `json:"deletePath"`
}

func (a *App) updateWebDAVUser(w http.ResponseWriter, r *http.Request) {
	var in webDAVUserChange
	if !httpx.Decode(w, r, &in) {
		return
	}
	if strings.EqualFold(strings.TrimSpace(in.Action), "delete") {
		a.deleteWebDAVUser(w, r, in.ID, in.DeletePath)
		return
	}
	pathValue := filepath.Clean(strings.TrimSpace(in.Path))
	username := strings.TrimSpace(in.Username)
	if !validWebDAVPath(pathValue) || !validWebDAVUser(username) {
		httpx.Error(w, 400, "请填写有效的 WebDAV 共享目录和用户名")
		return
	}
	if err := ensureWebDAVDirectory(pathValue); err != nil {
		httpx.Error(w, 400, "无法创建 WebDAV 共享目录")
		return
	}
	passwordChanged := in.Password != ""
	var hash []byte
	if passwordChanged {
		var err error
		hash, err = passwordHash(in.Password)
		if err != nil {
			httpx.Error(w, 500, "无法生成 WebDAV 密码摘要")
			return
		}
	}

	a.mu.Lock()
	existing := a.webdavUsers[in.ID]
	if in.ID != 0 && existing == nil {
		a.mu.Unlock()
		httpx.Error(w, 404, "WebDAV 账户不存在")
		return
	}
	if duplicate := a.webdavUsersByName[username]; duplicate != nil && duplicate.id != in.ID {
		a.mu.Unlock()
		httpx.Error(w, 400, "WebDAV 用户名已存在")
		return
	}
	if !passwordChanged {
		if existing == nil || len(existing.hash) == 0 {
			a.mu.Unlock()
			httpx.Error(w, 400, "新增 WebDAV 账户时必须填写密码")
			return
		}
		hash = append([]byte(nil), existing.hash...)
	}
	nextUsers := cloneWebDAVUsers(a.webdavUsers)
	updated := &webDAVAccount{id: in.ID, username: username, path: pathValue, hash: hash, handler: newWebDAVHandler(pathValue)}
	if existing != nil {
		updated.id = existing.id
	}
	cfg := a.config
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		a.mu.Unlock()
		httpx.Error(w, 500, "无法保存 WebDAV 账户")
		return
	}
	if existing == nil {
		result, insertErr := tx.Exec("INSERT INTO panel_webdav_users(username,path,hash) VALUES(?,?,?)", username, pathValue, hash)
		if insertErr != nil {
			_ = tx.Rollback()
			a.mu.Unlock()
			httpx.Error(w, 500, "无法保存 WebDAV 账户")
			return
		}
		updated.id, insertErr = result.LastInsertId()
		if insertErr != nil || updated.id <= 0 {
			_ = tx.Rollback()
			a.mu.Unlock()
			httpx.Error(w, 500, "无法保存 WebDAV 账户")
			return
		}
	} else {
		if _, err = tx.Exec("UPDATE panel_webdav_users SET username=?,path=?,hash=? WHERE id=?", username, pathValue, hash, existing.id); err != nil {
			_ = tx.Rollback()
			a.mu.Unlock()
			httpx.Error(w, 500, "无法保存 WebDAV 账户")
			return
		}
	}
	nextUsers[updated.id] = updated
	cfg, err = writeWebDAVConfigLocked(tx, cfg, nextUsers)
	if err != nil {
		_ = tx.Rollback()
		a.mu.Unlock()
		httpx.Error(w, 500, "无法保存 WebDAV 账户")
		return
	}
	if err = tx.Commit(); err != nil {
		a.mu.Unlock()
		httpx.Error(w, 500, "无法保存 WebDAV 账户")
		return
	}
	firstBefore := firstWebDAVUser(a.webdavUsers)
	firstAfter := firstWebDAVUser(nextUsers)
	passwordFile := a.webdavPasswordFile
	a.applyWebDAVUsersLocked(nextUsers, cfg)
	if passwordChanged && firstBefore != nil && firstAfter != nil && firstBefore.id == firstAfter.id && firstAfter.id == updated.id {
		_ = os.Remove(passwordFile)
	}
	a.mu.Unlock()
	a.webdavInfo(w, r)
}

func webDAVDirectoryEmpty(root string) (bool, error) {
	file, err := os.Open(root)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, errors.New("WebDAV 共享路径不是目录")
	}
	_, err = file.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return false, err
}

func webDAVPathUsedByOther(users map[int64]*webDAVAccount, id int64, root string) bool {
	for otherID, user := range users {
		if otherID != id && filepath.Clean(user.path) == filepath.Clean(root) {
			return true
		}
	}
	return false
}

func (a *App) deleteWebDAVUser(w http.ResponseWriter, r *http.Request, id int64, inDeletePath *bool) {
	if id <= 0 {
		httpx.Error(w, 400, "无效的 WebDAV 账户")
		return
	}
	a.mu.Lock()
	current := a.webdavUsers[id]
	if current == nil {
		a.mu.Unlock()
		httpx.Error(w, 404, "WebDAV 账户不存在")
		return
	}
	if len(a.webdavUsers) <= 1 {
		a.mu.Unlock()
		httpx.Error(w, 400, "至少需要保留一个 WebDAV 账户")
		return
	}
	nextUsers := cloneWebDAVUsers(a.webdavUsers)
	delete(nextUsers, id)
	empty, err := webDAVDirectoryEmpty(current.path)
	if err != nil {
		a.mu.Unlock()
		httpx.Error(w, 400, "无法检查 WebDAV 共享目录")
		return
	}
	if !empty && inDeletePath == nil {
		a.mu.Unlock()
		httpx.Error(w, 409, "WebDAV 共享目录中还有内容，请确认是否删除目录")
		return
	}
	removePath := empty || (inDeletePath != nil && *inDeletePath)
	if removePath && webDAVPathUsedByOther(a.webdavUsers, id, current.path) {
		removePath = false
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		a.mu.Unlock()
		httpx.Error(w, 500, "无法删除 WebDAV 账户")
		return
	}
	if _, err = tx.Exec("DELETE FROM panel_webdav_users WHERE id=?", id); err != nil {
		_ = tx.Rollback()
		a.mu.Unlock()
		httpx.Error(w, 500, "无法删除 WebDAV 账户")
		return
	}
	cfg, err := writeWebDAVConfigLocked(tx, a.config, nextUsers)
	if err != nil {
		_ = tx.Rollback()
		a.mu.Unlock()
		httpx.Error(w, 500, "无法删除 WebDAV 账户")
		return
	}
	if err = tx.Commit(); err != nil {
		a.mu.Unlock()
		httpx.Error(w, 500, "无法删除 WebDAV 账户")
		return
	}
	wasFirst := firstWebDAVUser(a.webdavUsers).id == id
	passwordFile := a.webdavPasswordFile
	a.applyWebDAVUsersLocked(nextUsers, cfg)
	pathRemoved := false
	if removePath {
		if err := os.RemoveAll(current.path); err == nil {
			pathRemoved = true
		}
	}
	if wasFirst {
		_ = os.Remove(passwordFile)
	}
	a.mu.Unlock()
	a.webdavInfoWithPath(w, &pathRemoved)
}
