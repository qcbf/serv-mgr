package system

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestSSHAuthChanges(t *testing.T) {
	cfg := effectiveSSH("permitrootlogin without-password\nauthenticationmethods publickey password\nkbdinteractiveauthentication no\n")
	if cfg["permitrootlogin"] != "prohibit-password" || cfg["authenticationmethods"] != "publickey password" {
		t.Fatalf("failed to parse sshd output %v", cfg)
	}
	base := sshHeader + "ClientAliveInterval 7200\nClientAliveCountMax 0\n"
	for mode, target := range map[string]string{"password": "password", "key": "publickey", "both": "publickey password"} {
		fields, err := sshDirectives(change{Mode: mode, RootLogin: "prohibit-password", Port: 45678})
		if err != nil || fields["AuthenticationMethods"] != target || fields["KbdInteractiveAuthentication"] != "no" {
			t.Fatalf("wrong mode %v %v", fields, err)
		}
		content, err := sshContent(base, fields)
		if err != nil || !strings.Contains(content, "ClientAliveInterval 7200\n") || !strings.Contains(content, "ClientAliveCountMax 0\n") {
			t.Fatal("lost previous keepalive preferences", err)
		}
		next, err := sshContent(content, map[string]string{"Port": "1234"})
		if err != nil || next != strings.Replace(content, "Port 45678", "Port 1234", 1) {
			t.Fatal("port change must preserve auth preferences", err)
		}
	}
	negative := -1
	for _, c := range []change{{}, {Port: -1}, {Port: 65536}, {Mode: "both\nPort 80"}, {RootLogin: "yes\nPermitEmptyPasswords yes"}, {Interval: &negative}, {Count: &negative}} {
		if _, err := sshDirectives(c); err == nil {
			t.Errorf("bad setting accepted %+v", c)
		}
	}
	if _, err := sshContent("Port 22\n", map[string]string{"Port": "1234"}); err == nil {
		t.Fatal("unmanaged config overwritten")
	}
}

func TestSSHKeyGenerationAndEditing(t *testing.T) {
	for _, pass := range []string{"", "test-only passphrase"} {
		result := data{}
		input := "# test\r\nunsupported\n"
		updated, err := editSSHKeys(input, change{Action: "key-generate", Value: "笔记本", Passphrase: pass}, result)
		if err != nil {
			t.Fatal(err)
		}
		secret := []byte(result["privateKey"].(string))
		var signer ssh.Signer
		if pass == "" {
			signer, err = ssh.ParsePrivateKey(secret)
		} else {
			if _, e := ssh.ParsePrivateKey(secret); e == nil {
				t.Fatal("unencrypted private key")
			}
			signer, err = ssh.ParsePrivateKeyWithPassphrase(secret, []byte(pass))
		}
		if err != nil || signer.PublicKey().Type() != "ssh-ed25519" || ssh.FingerprintSHA256(signer.PublicKey()) != result["fingerprint"] {
			t.Fatalf("key pair mismatch %v", err)
		}
		pub := result["publicKey"].(string)
		if updated != input+pub+"\n" || strings.Contains(updated, "PRIVATE KEY") {
			t.Fatal("only public key should be written")
		}
		for _, bad := range []string{pub + "\n" + pub, string(secret), "no key", strings.Replace(pub, "ssh-ed25519", "ssh-rsa", 1)} {
			if _, err := editSSHKeys("", change{Action: "key-add", Value: bad}, data{}); err == nil {
				t.Fatal("accepted invalid public key")
			}
		}
		if _, err := editSSHKeys(updated, change{Action: "key-add", Value: pub}, data{}); err == nil {
			t.Fatal("duplicate accepted")
		}
		opt := `restrict,command="echo hello" ` + pub
		added, err := editSSHKeys(input, change{Action: "key-add", Value: opt}, data{})
		key, ok := parseSSHKey(2, opt)
		if err != nil || !ok || key.Comment != "笔记本" || key.Fingerprint != result["fingerprint"] || added != input+opt+"\n" {
			t.Fatal("SSH key options lost", err)
		}
		removed, err := editSSHKeys(added, change{Action: "key-remove", Value: key.ID}, data{})
		if err != nil || removed != input {
			t.Fatal("failed to preserve unrelated key lines", err)
		}
	}
}

func TestSSHAccountResolution(t *testing.T) {
	const passwd = "root:x:0:0::/root:/bin/bash\nuser:x:1001:1002::/home/user:/bin/sh\nother:x:1002:1002::/home/../etc:/bin/sh\n"
	user, err := findSSHAccount(passwd, "user")
	if err != nil || user.uid != 1001 || user.gid != 1002 || user.home != "/home/user" {
		t.Fatal(user, err)
	}
	for _, name := range []string{"root/../etc", "root,host=foo", "invalid", "other"} {
		if _, err := findSSHAccount(passwd, name); err == nil {
			t.Fatal("accepted bad account", name)
		}
	}
}

func TestSSHFiles(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux directory and ownership semantics")
	}
	home := t.TempDir()
	user := sshAccount{home: home, uid: os.Getuid(), gid: os.Getgid()}
	if dir, err := sshDirectory(user, false); dir != nil || err != nil {
		t.Fatalf("unexpected directory: %v %v", dir, err)
	}
	dir, err := sshDirectory(user, true)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := saveSSHKeys(dir, user, "initial", ""); err != nil {
		t.Fatal(err)
	}
	if err := saveSSHKeys(dir, user, "new", ""); err == nil {
		t.Fatal("unexpected overwrite")
	}
	if err := saveSSHKeys(dir, user, "new", digest("wrong")); err == nil {
		t.Fatal("stale revision accepted")
	}
	if err := saveSSHKeys(dir, user, "new", digest("initial")); err != nil {
		t.Fatal(err)
	}
	info, err := dir.Stat("authorized_keys")
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("incorrect permissions", err)
	}
	if err := dir.Remove("authorized_keys"); err != nil {
		t.Fatal(err)
	}
	if err := dir.Symlink("other", "authorized_keys"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readSSHKeys(dir); err == nil {
		t.Fatal("accepted symbolic link")
	}
	cfg := filepath.Join(home, "ssh.conf")
	if err := storeText(cfg, "next", "", 0644); err != nil {
		t.Fatal(err)
	}
	if err := restoreSSH(cfg, "old", "stale"); err == nil {
		t.Fatal("overwrote a third-party edit")
	}
	if err := restoreSSH(cfg, "old", "next"); err != nil {
		t.Fatal(err)
	}
	if err := restoreSSH(cfg, "", "old"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg); !os.IsNotExist(err) {
		t.Fatal("failed to roll back newly created SSH file")
	}
}
