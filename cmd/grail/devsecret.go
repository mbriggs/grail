package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

const (
	secretEnv         = "SECRET_KEY_BASE"
	previousSecretEnv = "SECRET_KEY_BASE_PREVIOUS" // Separated by spaces.
)

// developmentSecret is the key that a development app signs with when none is
// configured. An app that made its own would replace it on every rebuild, and
// open pages would hold signatures it no longer accepts.
func (c cli) developmentSecret() string {
	// An empty value is a choice too, such as testing a missing key.
	if _, set := c.env[secretEnv]; set {
		return ""
	}
	if _, set := os.LookupEnv(secretEnv); set {
		return ""
	}
	cache, err := os.UserCacheDir()
	if err == nil {
		var secret string
		if secret, err = storedSecret(cache, c.path(".")); err == nil {
			return secret
		}
	}
	fmt.Fprintf(os.Stderr, "development key: %v\nUsing a new key until this server stops.\n", err)
	return newSecret()
}

func newSecret() string {
	var key [32]byte
	rand.Read(key[:])
	return hex.EncodeToString(key[:])
}

// storedSecret keeps one key for each app directory. It stays out of the app,
// where an older .gitignore would let it be committed.
func storedSecret(cache, app string) (string, error) {
	app, err := filepath.Abs(app)
	if err != nil {
		return "", err
	}
	if app, err = filepath.EvalSymlinks(app); err != nil {
		return "", err
	}
	name := sha256.Sum256([]byte(app))
	dir := filepath.Join(cache, "grail", "development-keys")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return "", err
	}
	if rel, relErr := filepath.Rel(app, dir); relErr == nil && filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s is inside the app, where it could be committed", dir)
	}
	path := filepath.Join(dir, hex.EncodeToString(name[:]))
	secret, err := readSecret(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return secret, err
	}
	secret = newSecret()
	err = publishSecret(dir, path, secret)
	if errors.Is(err, fs.ErrExist) {
		return readSecret(path) // Another server created it first.
	}
	if err != nil {
		return "", err
	}
	return secret, nil
}

func readSecret(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	// Windows has no such permission bits.
	shared := runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0
	if !info.Mode().IsRegular() || info.Size() != 64 || shared {
		return "", fmt.Errorf("%s is not a private key file, delete it to create another", path)
	}
	// #nosec G304 -- The name is a hash inside the user's cache directory.
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if _, err = hex.DecodeString(string(data)); err != nil {
		return "", fmt.Errorf("%s: %w, delete it to create another", path, err)
	}
	return string(data), nil
}

// publishSecret links a finished file into place, so another server sees the
// whole key or none and the first one wins.
func publishSecret(dir, path, secret string) (err error) {
	f, err := os.CreateTemp(dir, "new-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(f.Name())) }()
	_, err = f.WriteString(secret)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}
