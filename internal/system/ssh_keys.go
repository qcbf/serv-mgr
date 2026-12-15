package system

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/crypto/ssh"
)

type sshAccount struct {
	name, home string
	uid, gid   int
}

type sshKey struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Comment     string `json:"comment"`
	Fingerprint string `json:"fingerprint"`
	PublicKey   string `json:"publicKey"`
}

// Resolve ownership and directory exclusively from the local account database.
func findSSHAccount(passwd, name string) (sshAccount, error) {
	if !slices.Contains(loginUsers(passwd), name) || strings.ContainsAny(name, ",=") {
		return sshAccount{}, errors.New("请选择本地登录账户")
	}
	for line := range strings.SplitSeq(passwd, "\n") {
		f := strings.Split(line, ":")
		if len(f) != 7 || f[0] != name {
			continue
		}
		uid, uerr := strconv.ParseUint(f[2], 10, 32)
		gid, gerr := strconv.ParseUint(f[3], 10, 32)
		if uerr != nil || gerr != nil || uid == 0xffffffff || gid == 0xffffffff || !validPath(f[5]) || f[5] == "/" {
			break
		}
		return sshAccount{name: name, home: f[5], uid: int(uid), gid: int(gid)}, nil
	}
	return sshAccount{}, errors.New("该账户缺少可用的主目录或用户信息")
}

func checkSSHKeyPath(ctx context.Context, user sshAccount, root map[string]string) error {
	cfg := root
	if user.name != "root" || cfg == nil {
		var err error
		if cfg, err = readSSH(ctx, user.name); err != nil {
			return err
		}
	}
	target := path.Join(user.home, ".ssh/authorized_keys")
	for _, f := range strings.Fields(cfg["authorizedkeysfile"]) {
		f = strings.NewReplacer("%h", user.home, "%u", user.name, "%U", strconv.Itoa(user.uid)).Replace(f)
		if f == ".ssh/authorized_keys" || f == target {
			return nil
		}
	}
	return fmt.Errorf("此账户使用自定义密钥路径 %s，请使用文件管理或终端", cfg["authorizedkeysfile"])
}

func sshKeysInfo(ctx context.Context, name string, root map[string]string, d data) error {
	passwd, err := loadText("/etc/passwd")
	if err != nil {
		return err
	}
	users := loginUsers(passwd)
	d["users"] = users
	if name == "" && len(users) != 0 {
		name = users[0]
	}
	user, err := findSSHAccount(passwd, name)
	if err != nil {
		return err
	}
	d["user"] = name
	d["keysPath"] = path.Join(user.home, ".ssh/authorized_keys")
	d["keysVersion"] = ""
	if err := checkSSHKeyPath(ctx, user, root); err != nil {
		return err
	}
	dir, err := sshDirectory(user, false)
	if err != nil || dir == nil {
		return err
	}
	defer dir.Close()
	text, version, err := readSSHKeys(dir)
	if err != nil {
		return err
	}
	keys := []sshKey{}
	for i, line := range strings.Split(text, "\n") {
		if key, ok := parseSSHKey(i, line); ok {
			keys = append(keys, key)
		}
	}
	d["keys"], d["keysVersion"] = keys, version
	return nil
}

func changeSSHKey(ctx context.Context, c change, result data) error {
	passwd, err := loadText("/etc/passwd")
	if err != nil {
		return err
	}
	user, err := findSSHAccount(passwd, c.Name)
	if err != nil {
		return err
	}
	if err := checkSSHKeyPath(ctx, user, nil); err != nil {
		return err
	}
	dir, err := sshDirectory(user, c.Action == "key-add" || c.Action == "key-generate")
	if err != nil {
		return err
	}
	if dir == nil {
		return errors.New("找不到该账户的密钥目录")
	}
	defer dir.Close()
	old, version, err := readSSHKeys(dir)
	if err != nil {
		return err
	}
	if c.Version != version {
		return errors.New("密钥列表已更新，请刷新后重试")
	}
	next, err := editSSHKeys(old, c, result)
	if err != nil {
		return err
	}
	return saveSSHKeys(dir, user, next, version)
}

func parseSSHKey(index int, line string) (sshKey, bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") || strings.ContainsAny(line, "\n\r\x00") {
		return sshKey{}, false
	}
	key, comment, options, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return sshKey{}, false
	}
	// ParseAuthorizedKey uses the key type from the base64 payload and ignores
	// the type written at the start of the record. OpenSSH needs both to match.
	plain := strings.TrimSpace(strings.TrimPrefix(line, strings.Join(options, ",")))
	if !strings.HasPrefix(plain, key.Type()+" ") && !strings.HasPrefix(plain, key.Type()+"\t") {
		return sshKey{}, false
	}
	return sshKey{ID: digest(strconv.Itoa(index) + "\n" + line), Type: key.Type(), Comment: comment,
		Fingerprint: ssh.FingerprintSHA256(key), PublicKey: line}, true
}

func editSSHKeys(text string, c change, result data) (string, error) {
	line := strings.TrimSpace(c.Value)
	switch c.Action {
	case "key-remove":
		// Keep comments, key options and even unsupported records byte-for-byte.
		lines := strings.SplitAfter(text, "\n")
		for i, l := range lines {
			if key, ok := parseSSHKey(i, l); ok && key.ID == c.Value {
				lines[i] = ""
				return strings.Join(lines, ""), nil
			}
		}
		return "", errors.New("未找到该公钥，请刷新密钥列表")
	case "key-generate":
		if strings.IndexFunc(line, unicode.IsControl) >= 0 {
			return "", errors.New("密钥备注不能包含换行等控制字符")
		}
		private, public, err := generateSSHKey(line, c.Passphrase)
		if err != nil {
			return "", err
		}
		result["privateKey"] = private
		line = public
	case "key-add":
	default:
		return "", errAction
	}
	key, valid := parseSSHKey(0, line)
	if !valid {
		return "", errors.New("请粘贴完整的一行 OpenSSH 公钥，不要粘贴私钥")
	}
	for i, current := range strings.Split(text, "\n") {
		if existing, ok := parseSSHKey(i, current); ok && existing.Fingerprint == key.Fingerprint {
			return "", errors.New("该账户已有此公钥")
		}
	}
	result["publicKey"] = line
	result["fingerprint"] = key.Fingerprint
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + line + "\n", nil
}

func generateSSHKey(comment, passphrase string) (string, string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	defer clear(priv)
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", "", err
	}
	var block *pem.Block
	if passphrase != "" {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, comment, []byte(passphrase))
	} else {
		block, err = ssh.MarshalPrivateKey(priv, comment)
	}
	if err != nil {
		return "", "", err
	}
	defer clear(block.Bytes)
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	if comment != "" {
		line += " " + comment
	}
	return string(pem.EncodeToMemory(block)), line, nil
}

func sshDirectory(user sshAccount, create bool) (*os.Root, error) {
	home, err := openFolder(user.home)
	if err != nil {
		return nil, fmt.Errorf("无法打开账户主目录 %s（%w）", user.home, err)
	}
	defer home.Close()
	p := path.Join(user.home, ".ssh")
	dir, err := openFolder(p)
	if !errors.Is(err, os.ErrNotExist) {
		return dir, err
	}
	if !create {
		return nil, nil
	}
	if err := home.Mkdir(".ssh", 0700); err != nil {
		return nil, err
	}
	dir, err = openFolder(p)
	if err != nil {
		return nil, err
	}
	f, err := dir.Open(".")
	if err == nil {
		err = f.Chown(user.uid, user.gid)
		_ = f.Close()
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func readSSHKeys(dir *os.Root) (string, string, error) {
	f, _, err := openRegular(dir, "authorized_keys")
	if errors.Is(err, os.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	text, err := readText(f)
	if err != nil {
		return "", "", err
	}
	return text, digest(text), nil
}

// Publish only the public authorization file, owned by the login account.
// The private key is returned in the generating response and never stored.
func saveSSHKeys(dir *os.Root, user sshAccount, next, version string) error {
	if len(next) > maxText {
		return errors.New("公钥文件过大，请通过终端编辑")
	}
	tmp := ".serv-mgr-" + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	defer f.Close()
	if _, err = f.WriteString(next); err != nil {
		return err
	}
	if err = f.Chown(user.uid, user.gid); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if version == "" {
		return dir.Link(tmp, "authorized_keys")
	}
	_, current, err := readSSHKeys(dir)
	if err != nil {
		return err
	}
	if current != version {
		return errors.New("密钥列表已更新，请刷新后重试")
	}
	return dir.Rename(tmp, "authorized_keys")
}
