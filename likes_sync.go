package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

const (
	defaultLikesSyncInterval = time.Hour
	likesSyncTimeout         = 10 * time.Minute
	syncAccessExpired        = "access_expired"
	syncProviderError        = "provider_error"
	syncStorageError         = "storage_error"
)

type likesCredential struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type likesSync struct {
	ctx      context.Context
	yandex   yandex
	store    *libraryStore
	cipher   cipher.AEAD
	interval time.Duration
	mu       sync.Mutex
	workers  map[int64]*likesSyncWorker
}

type likesSyncWorker struct {
	cancel  context.CancelFunc
	done    chan struct{}
	running bool
}

type likesSyncInfo struct {
	Enabled        bool       `json:"enabled"`
	Running        bool       `json:"running"`
	LastSuccess    *time.Time `json:"lastSuccess,omitempty"`
	IntervalMillis int64      `json:"intervalMillis"`
	Error          string     `json:"error,omitempty"`
}

func likesSyncInterval(raw string) (time.Duration, error) {
	if raw == "" {
		return defaultLikesSyncInterval, nil
	}
	interval, err := time.ParseDuration(raw)
	if err != nil || interval < time.Second {
		return 0, errors.New("MUSIC_LIKES_SYNC_INTERVAL must be a Go duration of at least 1s (for example 1h)")
	}
	return interval, nil
}

func openLikesSync(ctx context.Context, root string, y yandex, store *libraryStore, interval time.Duration) (*likesSync, error) {
	// The key is private to the server and separate from SQLite, so neither
	// the database nor a browser cookie alone can unlock a collector token.
	path := filepath.Join(root, "likes-sync.key")
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		rand.Read(key)
		err = writePrivateFile(path, key)
	}
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("incorrect likes-sync key length")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	s := &likesSync{ctx: ctx, yandex: y, store: store, cipher: aead, interval: interval, workers: make(map[int64]*likesSyncWorker)}
	stored, err := s.savedCredentials()
	if err != nil {
		return nil, err
	}
	credentials := make(map[int64]likesCredential, len(stored))
	for uid, sealed := range stored {
		credential, err := s.open(uid, sealed)
		if err != nil {
			if err := s.recordResult(ctx, uid, syncAccessExpired); err != nil {
				return nil, err
			}
			continue
		}
		credentials[uid] = credential
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for uid, credential := range credentials {
		s.startWorker(uid, credential)
	}
	return s, nil
}

func (s *likesSync) savedCredentials() (map[int64][]byte, error) {
	rows, err := s.store.db.QueryContext(s.ctx, `SELECT account_uid, credential FROM likes_collectors WHERE credential IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stored := make(map[int64][]byte)
	for rows.Next() {
		var uid int64
		var sealed []byte
		if err := rows.Scan(&uid, &sealed); err != nil {
			return nil, err
		}
		stored[uid] = sealed
	}
	return stored, rows.Err()
}

func (s *likesSync) open(uid int64, sealed []byte) (likesCredential, error) {
	data, err := s.cipher.Open(nil, nil, sealed, []byte(strconv.FormatInt(uid, 10)))
	if err != nil {
		return likesCredential{}, err
	}
	var credential likesCredential
	if err := json.Unmarshal(data, &credential); err != nil {
		return likesCredential{}, err
	}
	if credential.Token == "" {
		return likesCredential{}, errors.New("empty collector credential")
	}
	return credential, nil
}

func (s *likesSync) enable(ctx context.Context, uid int64, credential likesCredential) error {
	plain, err := json.Marshal(credential)
	if err != nil {
		return err
	}
	sealed := s.cipher.Seal(nil, nil, plain, []byte(strconv.FormatInt(uid, 10)))
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.store.db.ExecContext(ctx, `INSERT INTO likes_collectors (account_uid, credential) VALUES (?, ?)
		ON CONFLICT (account_uid) DO UPDATE SET credential = excluded.credential, error_code = ''`, uid, sealed); err != nil {
		return err
	}
	s.stopWorker(uid)
	s.startWorker(uid, credential)
	return nil
}

func (s *likesSync) disable(ctx context.Context, uid int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.store.db.ExecContext(ctx, `DELETE FROM likes_collectors WHERE account_uid = ?`, uid); err != nil {
		return err
	}
	s.stopWorker(uid)
	return nil
}

func (s *likesSync) startWorker(uid int64, credential likesCredential) {
	ctx, cancel := context.WithCancel(s.ctx)
	worker := &likesSyncWorker{cancel: cancel, done: make(chan struct{}), running: true}
	s.workers[uid] = worker
	go s.collect(ctx, uid, credential, worker)
}

func (s *likesSync) stopWorker(uid int64) {
	if worker := s.workers[uid]; worker != nil {
		delete(s.workers, uid)
		worker.cancel()
	}
}

func (s *likesSync) setRunning(uid int64, worker *likesSyncWorker) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workers[uid] != worker {
		return false
	}
	worker.running = true
	return true
}

func (s *likesSync) collect(ctx context.Context, uid int64, credential likesCredential, worker *likesSyncWorker) {
	defer close(worker.done)
	defer worker.cancel()
	for ctx.Err() == nil && s.setRunning(uid, worker) {
		observedAt := time.Now()
		var snapshot librarySnapshot
		var err error
		if !credential.ExpiresAt.IsZero() && !observedAt.Before(credential.ExpiresAt) {
			err = errUnauthorized
		} else {
			fetch, cancel := context.WithTimeout(ctx, likesSyncTimeout)
			snapshot, err = s.yandex.library(fetch, credential.Token, uid)
			cancel()
		}
		if !s.finish(ctx, uid, worker, snapshot, observedAt, err) {
			return
		}
		next := observedAt.Add(s.interval)
		if credential.ExpiresAt.After(observedAt) && credential.ExpiresAt.Before(next) {
			next = credential.ExpiresAt
		}
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *likesSync) finish(ctx context.Context, uid int64, worker *likesSyncWorker, snapshot librarySnapshot, at time.Time, fetchErr error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A disabled or replaced collector must not commit an in-flight response.
	if ctx.Err() != nil || s.workers[uid] != worker {
		return false
	}
	worker.running = false
	code := ""
	switch {
	case errors.Is(fetchErr, errUnauthorized):
		code = syncAccessExpired
	case fetchErr != nil:
		code = syncProviderError
	default:
		if err := s.store.saveLikes(ctx, snapshot, at); err != nil {
			code = syncStorageError
			log.Printf("Cannot save background likes snapshot: %v", err)
		}
	}
	if err := s.recordResult(ctx, uid, code); err != nil {
		log.Printf("Cannot save likes sync status: %v", err)
		return true
	}
	if code == syncAccessExpired {
		s.stopWorker(uid)
		return false
	}
	return true
}

func (s *likesSync) recordResult(ctx context.Context, uid int64, code string) error {
	_, err := s.store.db.ExecContext(ctx, `UPDATE likes_collectors SET error_code = ?,
		credential = CASE WHEN ? = 'access_expired' THEN NULL ELSE credential END WHERE account_uid = ?`, code, code, uid)
	return err
}

func (s *likesSync) status(ctx context.Context, uid int64) (likesSyncInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := likesSyncInfo{IntervalMillis: s.interval.Milliseconds()}
	if worker := s.workers[uid]; worker != nil {
		result.Running = worker.running
	}
	err := s.store.db.QueryRowContext(ctx, `SELECT credential IS NOT NULL, error_code FROM likes_collectors WHERE account_uid = ?`, uid).
		Scan(&result.Enabled, &result.Error)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	last, err := lastLibrarySync(ctx, s.store.db, uid, likesSource)
	if !last.IsZero() {
		result.LastSuccess = &last
	}
	return result, err
}
