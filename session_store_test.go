package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestSessionStoreRejectsTamperingAndExpiredSessions(t *testing.T) {
	root := t.TempDir()
	store, err := openSessionStore(root)
	if err != nil {
		t.Fatal(err)
	}
	id := randomID()
	profile := listenerProfile{Name: "Test profile"}
	expiration := time.Now().Add(time.Hour)
	if err := store.save(id, "test-access-token", profile, expiration, 42); err != nil {
		t.Fatal(err)
	}
	path := store.path(id)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("unexpected session file permissions: %o", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("test-access-token")) || bytes.Contains(data, []byte(profile.Name)) {
		t.Fatal("session data was stored as plaintext")
	}
	if got := store.load(id, time.Now()); got == nil || got.token != "test-access-token" ||
		got.profile != profile || !got.expiresAt.Equal(expiration) || got.uid != 42 {
		t.Fatal("saved session could not be restored")
	}
	wrongID := randomID()
	if err := os.WriteFile(store.path(wrongID), data, 0600); err != nil {
		t.Fatal(err)
	}
	if store.load(wrongID, time.Now()) != nil {
		t.Fatal("another cookie decrypted the session")
	}
	var tampered sessionRecord
	if err := json.Unmarshal(data, &tampered); err != nil {
		t.Fatal(err)
	}
	tampered.ExpiresAt = expiration.Add(time.Hour)
	data, err = json.Marshal(tampered)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if store.load(id, time.Now()) != nil {
		t.Fatal("changing expiry on disk must invalidate the session")
	}
	if err := store.save(id, "old-token", profile, time.Now().Add(-time.Second), 0); err != nil {
		t.Fatal(err)
	}
	reopened, err := openSessionStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(reopened.path(id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired session was not removed on startup: %v", err)
	}
}
