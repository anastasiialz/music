package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func mockYandex(transport testTransport) yandex {
	return yandex{http: &http.Client{Transport: transport}, musicURL: "https://music.test", oauthURL: "https://oauth.test"}
}

func upstreamResult(code int, body string) (*http.Response, error) {
	w := httptest.NewRecorder()
	w.WriteHeader(code)
	_, _ = io.WriteString(w, body)
	return w.Result(), nil
}

func openTestLikesSync(t *testing.T, root string, store *libraryStore, y yandex, interval time.Duration) (*likesSync, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	syncer, err := openLikesSync(ctx, root, y, store, interval)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	stop := func() {
		cancel()
		syncer.mu.Lock()
		workers := make([]*likesSyncWorker, 0, len(syncer.workers))
		for _, worker := range syncer.workers {
			workers = append(workers, worker)
		}
		syncer.mu.Unlock()
		for _, worker := range workers {
			<-worker.done
		}
	}
	t.Cleanup(stop)
	return syncer, stop
}

func awaitSync(t *testing.T, syncer *likesSync, predicate func(likesSyncInfo) bool) likesSyncInfo {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		info, err := syncer.status(ctx, 42)
		if err != nil {
			t.Fatal(err)
		}
		if predicate(info) {
			return info
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for collector, last status: %+v", info)
		case <-tick.C:
		}
	}
}

func TestLikesSyncCollectsWithoutSessionAndResumesAfterRestart(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	const token = "test-collector-token-never-in-plaintext"
	var step, calls atomic.Int32
	firstLikes := `{"result":{"library":{"uid":42,"tracks":[{"id":1,"timestamp":"2025-11-20T11:00:00+03:00"},{"id":2}]}}}`
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/users/42/likes/tracks":
			calls.Add(1)
			if r.Header.Get("Authorization") != "OAuth "+token {
				t.Error("likes request did not use the collector token")
			}
			switch step.Load() {
			case 0:
				return upstreamResult(200, firstLikes)
			case 1:
				return upstreamResult(200, `{"result":{"library":{"trackCount":2,"tracks":[{"id":1}]}}}`)
			case 2:
				return upstreamResult(503, "")
			case 3:
				return upstreamResult(200, `{"result":{"library":{"uid":42,"tracks":[{"id":1}]}}}`)
			default:
				return upstreamResult(401, "")
			}
		case "/tracks":
			if r.Header.Get("Authorization") != "" {
				t.Error("collector token was sent to the public metadata endpoint")
			}
			return upstreamResult(200, `{"result":[{"id":1,"title":"Синтетический трек","genre":"rock","albums":[{"year":1995}],"artists":[{"name":"Группа"}]}]}`)
		case "/genres":
			return upstreamResult(200, `{"result":[{"id":"rock","title":"Рок из каталога"}]}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			return upstreamResult(500, "")
		}
	})
	syncer, stop := openTestLikesSync(t, root, store, y, 60*time.Millisecond)
	if calls.Load() != 0 {
		t.Fatal("an account with no consent must not be collected")
	}
	if err := syncer.enable(t.Context(), 42, likesCredential{Token: token, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	first := awaitSync(t, syncer, func(info likesSyncInfo) bool { return info.LastSuccess != nil }).LastSuccess
	second := awaitSync(t, syncer, func(info likesSyncInfo) bool {
		return info.LastSuccess != nil && info.LastSuccess.After(*first)
	}).LastSuccess
	step.Store(1)
	awaitSync(t, syncer, func(info likesSyncInfo) bool { return info.Error == syncProviderError && !info.Running })
	observed, err := lastLibrarySync(t.Context(), store.db, 42, likesSource)
	if err != nil || observed.Before(*second) {
		t.Fatalf("missing last successful sync: %s (%v)", observed, err)
	}
	step.Store(2)
	failedCalls := calls.Load()
	awaitSync(t, syncer, func(info likesSyncInfo) bool {
		return calls.Load() > failedCalls && !info.Running && info.Error == syncProviderError
	})
	assertSync(t, store, 42, likesSource, observed)
	assertLikes(t, store, 42, map[string]time.Time{"1": time.Date(2025, 11, 20, 8, 0, 0, 0, time.UTC), "2": {}})
	stop()
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	key, err := os.Stat(filepath.Join(root, "likes-sync.key"))
	if err != nil || key.Mode().Perm() != 0600 {
		t.Fatalf("collector key is not private: %v %v", key, err)
	}
	disk, err := os.ReadFile(filepath.Join(root, "library.sqlite"))
	if err != nil || bytes.Contains(disk, []byte(token)) {
		t.Fatalf("collector token was not encrypted in SQLite: %v", err)
	}

	step.Store(3)
	store = openTestLibrary(t, root)
	syncer, _ = openTestLikesSync(t, root, store, y, time.Hour)
	after := awaitSync(t, syncer, func(info likesSyncInfo) bool {
		return info.Enabled && info.Error == "" && info.LastSuccess != nil && info.LastSuccess.After(observed)
	})
	cached, catalog, err := store.savedLibrary(t.Context(), 42)
	if err != nil || !catalog || cached.stats.Tracks != 1 || len(cached.tracks) != 1 || cached.tracks[0].Title != "Синтетический трек" || cached.stats.Genres[0].Name != "Рок из каталога" {
		t.Fatalf("saved dashboard lost metadata: %+v %v", cached, err)
	}
	var eventCount int
	if err := store.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM library_like_events`).Scan(&eventCount); err != nil || eventCount != 3 {
		t.Fatalf("expected two additions and one removal, got %d (%v)", eventCount, err)
	}
	var lower, upper int64
	var exact sql.NullInt64
	err = store.db.QueryRowContext(t.Context(), `SELECT previous_sync_at_ns, observed_at_ns, occurred_at_ns
		FROM library_like_events WHERE account_uid = 42 AND track_id = '2' AND kind = 'removed'`).Scan(&lower, &upper, &exact)
	if err != nil || lower != observed.UnixNano() || upper != after.LastSuccess.UnixNano() || exact.Valid {
		t.Fatalf("invalid removal interval: %d..%d (exact: %v, error: %v)", lower, upper, exact, err)
	}
}

func TestLikesSyncDisableCancelsInflightImport(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	received, release := make(chan struct{}), make(chan struct{})
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		close(received)
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return upstreamResult(200, `{"result":{"library":{"tracks":[]}}}`)
	})
	syncer, stop := openTestLikesSync(t, root, store, y, time.Hour)
	if err := syncer.enable(t.Context(), 42, likesCredential{Token: "collector"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-received:
	case <-time.After(5 * time.Second):
		t.Fatal("collector never began")
	}
	syncer.mu.Lock()
	done := syncer.workers[42].done
	syncer.mu.Unlock()
	if err := syncer.disable(t.Context(), 42); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("disabled collector never stopped")
	}
	assertSync(t, store, 42, likesSource, time.Time{})
	stop()
	restarted, _ := openTestLikesSync(t, root, store, y, time.Hour)
	info, err := restarted.status(t.Context(), 42)
	if err != nil || info.Enabled || info.Running || info.LastSuccess != nil {
		t.Fatalf("disabled collector resumed: %+v %v", info, err)
	}
}

func TestLikesSyncPausesExpiredOrRevokedAccess(t *testing.T) {
	for _, revoked := range []bool{false, true} {
		t.Run(fmt.Sprint("revoked=", revoked), func(t *testing.T) {
			root := t.TempDir()
			store := openTestLibrary(t, root)
			var calls atomic.Int32
			y := mockYandex(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				return upstreamResult(403, "")
			})
			syncer, stop := openTestLikesSync(t, root, store, y, 20*time.Millisecond)
			credential := likesCredential{Token: "collector", ExpiresAt: time.Now().Add(-time.Minute)}
			if revoked {
				credential.ExpiresAt = time.Now().Add(time.Hour)
			}
			if err := syncer.enable(t.Context(), 42, credential); err != nil {
				t.Fatal(err)
			}
			awaitSync(t, syncer, func(info likesSyncInfo) bool { return !info.Enabled && info.Error == syncAccessExpired })
			stop()
			restarted, _ := openTestLikesSync(t, root, store, y, time.Hour)
			info, err := restarted.status(t.Context(), 42)
			if err != nil || info.Enabled || info.Running || info.Error != syncAccessExpired || (calls.Load() == 1) != revoked {
				t.Fatalf("expired authorization was not stopped: %+v, requests: %d, error: %v", info, calls.Load(), err)
			}
		})
	}
}

func TestLikesSyncHTTPRequiresSeparateConsentAndMatchingAccount(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	var grantedScope = requestedScope
	var account int64 = 99
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/device/code":
			if r.FormValue("scope") != musicScope || r.Form.Has("optional_scope") {
				t.Error("the collector must request only music:read")
			}
			return upstreamResult(200, `{"device_code":"secret-code","user_code":"SYNC","interval":1,"expires_in":300}`)
		case "/token":
			return upstreamResult(200, fmt.Sprintf(`{"access_token":"sync-token","scope":%q,"expires_in":3600}`, grantedScope))
		case "/account/status":
			if r.Header.Get("Authorization") != "OAuth sync-token" {
				t.Error("collector authorization used the browser token")
			}
			return upstreamResult(200, fmt.Sprintf(`{"result":{"account":{"uid":%d}}}`, account))
		case "/users/42/likes/tracks":
			return upstreamResult(200, `{"result":{"library":{"tracks":[]}}}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			return upstreamResult(500, "")
		}
	})
	syncer, _ := openTestLikesSync(t, root, store, y, time.Hour)
	session := &loginSession{token: "browser-token", uid: 42, expiresAt: time.Now().Add(time.Hour)}
	a := &app{libraryStore: store, likesSync: syncer, yandex: y, sessions: map[string]*loginSession{"login": session}}
	handler := a.handler()
	call := func(method, path string, signedIn bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/api/"+path, nil)
		if signedIn {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: "login"})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want || strings.Contains(w.Body.String(), "sync-token") || strings.Contains(w.Body.String(), "secret-code") {
			t.Fatalf("%s %s gave %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w
	}
	call("GET", "likes-sync", false, 401)
	call("POST", "likes-sync/login", false, 401)
	call("DELETE", "likes-sync", false, 401)
	for _, status := range []int{403, 403, 200} {
		call("POST", "likes-sync/login", true, 200)
		call("POST", "likes-sync/login/status", true, 202)
		session.collector.nextPoll = time.Now().Add(-time.Second)
		call("POST", "likes-sync/login/status", true, status)
		switch {
		case grantedScope != musicScope:
			grantedScope = musicScope
		case account != 42:
			account = 42
		}
	}
	awaitSync(t, syncer, func(info likesSyncInfo) bool { return info.Enabled && info.LastSuccess != nil })
	call("POST", "logout", true, 204)
	info, err := syncer.status(t.Context(), 42)
	if err != nil || !info.Enabled {
		t.Fatalf("logout disabled collection: %+v %v", info, err)
	}
	a.sessions["login"] = &loginSession{token: "browser-token", uid: 42, expiresAt: time.Now().Add(time.Hour)}
	call("DELETE", "likes-sync", true, 204)
	w := call("GET", "likes-sync", true, 200)
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil || info.Enabled || info.LastSuccess == nil {
		t.Fatalf("disable must preserve last snapshot and stop collection: %s", w.Body)
	}
}
