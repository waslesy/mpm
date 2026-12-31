//go:build !windows

package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const recordMagic = "Kiln:v1\x00"

// Read from the opened descriptor, never from a command line or an environment secret.
func recordCipher() (cipher.AEAD, error) {
	path := os.Getenv("KILN_KEY_FILE")
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	fromService := path == "" && dir != ""
	if fromService {
		path = filepath.Join(dir, "kiln.key")
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("set KILN_KEY_FILE to an absolute path or supply systemd credential kiln.key")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		// Not a missing account or an absent upload checkpoint.
		return nil, errors.New("cannot open Kiln key file")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("Kiln key must be a regular file")
	}
	uid, mode := info.Sys().(*syscall.Stat_t).Uid, info.Mode().Perm()
	// systemd can use an ACL for the unit UID. The group bits then show the ACL mask.
	unitACL := fromService && strings.HasPrefix(path, "/run/credentials/") && uid == 0 && mode == 0440
	if !unitACL && (uid != uint32(os.Geteuid()) || (mode != 0400 && mode != 0600)) {
		return nil, errors.New("Kiln key must be owned by the current user with mode 0400 or 0600")
	}
	var key [32]byte
	defer clear(key[:])
	if _, err := io.ReadFull(f, key[:]); err != nil || info.Size() != int64(len(key)) {
		return nil, errors.New("Kiln key must contain exactly 32 random bytes")
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func checkProtection() error { _, err := recordCipher(); return err }

func protect(path string, b []byte, decode bool) ([]byte, error) {
	box, err := recordCipher()
	if err != nil {
		return nil, err
	}
	return cryptRecord(box, path, b, decode)
}

func cryptRecord(box cipher.AEAD, path string, b []byte, decode bool) ([]byte, error) {
	// Bind to product and stable account/checkpoint name, not the machine's HOME.
	aad := []byte(recordMagic + configNamespace + "\x00" + filepath.Base(path))
	if !decode {
		return box.Seal([]byte(recordMagic), nil, b, aad), nil
	}
	body, ok := bytes.CutPrefix(b, []byte(recordMagic))
	if !ok {
		return nil, errors.New("unknown protected format; for trusted old JSON run kiln mpm migrate-vault")
	}
	return box.Open(body[:0], nil, body, aad)
}

func browser(u string) error { return exec.Command("xdg-open", u).Run() }
