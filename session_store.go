package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type sessionStore struct {
	dir string
}

type sessionRecord struct {
	ExpiresAt time.Time `json:"expiresAt"`
	Sealed    []byte    `json:"sealed"`
}

type storedSession struct {
	Token   string          `json:"token"`
	Profile listenerProfile `json:"profile"`
	UID     int64           `json:"uid,omitempty"`
}

func openSessionStore(root string) (sessionStore, error) {
	store := sessionStore{dir: filepath.Join(root, "sessions")}
	if err := os.MkdirAll(store.dir, 0700); err != nil {
		return sessionStore{}, err
	}
	entries, err := os.ReadDir(store.dir)
	if err != nil {
		return sessionStore{}, err
	}
	now := time.Now()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".session") {
			continue
		}
		path := filepath.Join(store.dir, entry.Name())
		record, err := readSessionRecord(path)
		if err == nil && !now.Before(record.ExpiresAt) {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return sessionStore{}, err
			}
		}
	}
	return store, nil
}

// The cookie ID stays with the browser. The disk filename cannot be used as
// the cookie or to derive the separate encryption key.
func (s sessionStore) path(id string) string {
	hash := sha256.Sum256([]byte("my-music session file\x00" + id))
	return filepath.Join(s.dir, hex.EncodeToString(hash[:])+".session")
}

func sessionCipher(id string) (cipher.AEAD, error) {
	key := sha256.Sum256([]byte("my-music session encryption\x00" + id))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func readSessionRecord(path string) (sessionRecord, error) {
	var record sessionRecord
	data, err := os.ReadFile(path)
	if err != nil {
		return record, err
	}
	err = json.Unmarshal(data, &record)
	return record, err
}

func (s sessionStore) save(id, token string, profile listenerProfile, expiresAt time.Time, uid int64) error {
	if s.dir == "" {
		return nil
	}
	aead, err := sessionCipher(id)
	if err != nil {
		return err
	}
	plain, err := json.Marshal(storedSession{Token: token, Profile: profile, UID: uid})
	if err != nil {
		return err
	}
	record := sessionRecord{
		ExpiresAt: expiresAt.UTC(),
		Sealed:    aead.Seal(nil, nil, plain, []byte(expiresAt.UTC().Format(time.RFC3339Nano))),
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return writePrivateFile(s.path(id), data)
}

func (s sessionStore) load(id string, now time.Time) *loginSession {
	if s.dir == "" {
		return nil
	}
	record, err := readSessionRecord(s.path(id))
	if err != nil {
		return nil
	}
	if !now.Before(record.ExpiresAt) {
		_ = s.remove(id)
		return nil
	}
	aead, err := sessionCipher(id)
	if err != nil {
		return nil
	}
	plain, err := aead.Open(nil, nil, record.Sealed, []byte(record.ExpiresAt.UTC().Format(time.RFC3339Nano)))
	if err != nil {
		return nil
	}
	var saved storedSession
	if err := json.Unmarshal(plain, &saved); err != nil || saved.Token == "" {
		return nil
	}
	return &loginSession{token: saved.Token, profile: saved.Profile, expiresAt: record.ExpiresAt, uid: saved.UID}
}

func (s sessionStore) remove(id string) error {
	if s.dir == "" {
		return nil
	}
	err := os.Remove(s.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
