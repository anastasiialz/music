package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const groupedHistory = `{"result":{"historyTabs":[
 {"date":"2026-12-10","items":[
  {"context":{"type":"playlist","data":{"itemId":{"uid":42,"kind":"5"}}},"tracks":[
   {"type":"track","data":{"itemId":{"trackId":"10","albumId":"50"}}},
   {"type":"track","data":{"itemId":{"trackId":10}}}]},
  {"context":{"type":"wave","data":{"itemId":{"seeds":["user:onyourwave"]}}},"tracks":[
   {"type":"track","data":{"itemId":{"trackId":"10"}}}]}]},
 {"date":"2026-12-01","items":[{"tracks":[{"type":"track","data":{"itemId":{"trackId":"20"}}}]}]}
]}}`

const overlappingHistory = `{"result":{"historyTabs":[
 {"date":"2026-12-10","items":[
  {"context":{"type":"wave","data":{"itemId":{"seeds":["user:onyourwave"]}}},"tracks":[
   {"type":"track","data":{"itemId":{"trackId":"10"}}}]},
  {"context":{"type":"playlist","data":{"itemId":{"kind":5,"uid":"42"}}},"tracks":[
   {"type":"track","data":{"itemId":{"trackId":"10","albumId":"50"}}}]}]}
]}}`

func TestYandexListeningHistoryKeepsDistinguishableRepeats(t *testing.T) {
	response := groupedHistory
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/music-history" || r.URL.Query().Get("fullModelsCount") != "0" ||
			r.Header.Get("Authorization") != "OAuth test-token" {
			t.Errorf("unexpected history request: %s %s", r.Method, r.URL)
		}
		return upstreamResult(200, response)
	})
	first, err := y.listeningHistory(t.Context(), "test-token")
	if err != nil || first.oldestDay != "2026-12-01" || len(first.records) != 4 {
		t.Fatalf("first history window: %+v, %v", first, err)
	}
	for i, record := range first.records {
		if record.source != []string{"playlist", "playlist", "wave", ""}[i] || !record.playedAt.IsZero() {
			t.Fatalf("unexpected source or inferred time: %+v", record)
		}
	}
	if first.records[0].key == first.records[1].key || first.records[0].key == first.records[2].key {
		t.Fatal("distinct visible listens shared a key")
	}
	response = overlappingHistory
	second, err := y.listeningHistory(t.Context(), "test-token")
	if err != nil || len(second.records) != 2 || second.records[0].key != first.records[2].key || second.records[1].key != first.records[0].key {
		t.Fatalf("reordered or shorter window changed keys: %+v, %v", second, err)
	}
	for _, malformed := range []string{`{}`, `{"result":{"historyTabs":null}}`,
		`{"result":{"historyTabs":[{"date":"yesterday"}]}}`,
		`{"result":{"historyTabs":[{"date":"2026-12-10","items":[{"tracks":[{"type":"track"}]}]}]}}`} {
		response = malformed
		if _, err := y.listeningHistory(t.Context(), "test-token"); err == nil {
			t.Errorf("accepted malformed history: %s", malformed)
		}
	}
	response = `{"result":{"historyTabs":[]}}`
	if empty, err := y.listeningHistory(t.Context(), "test-token"); err != nil || len(empty.records) != 0 || empty.oldestDay != "" {
		t.Fatalf("empty window: %+v, %v", empty, err)
	}
}

func TestListeningHistoryReportsPossibleGapAcrossEmptyWindowsAndRestart(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	type sample struct{ day, oldest, at string }
	// 22:00 UTC is already the next day in Moscow. Empty windows do not
	// provide evidence that the previous coverage day is still available.
	samples := []sample{
		{"2026-12-01", "2026-12-01", "2026-12-01T22:00:00Z"},
		{"", "", "2026-12-17T22:00:00Z"},
		{"2026-12-20", "2026-12-19", "2026-12-20T12:00:00Z"},
		{"2026-12-20", "2026-12-19", "2026-12-20T13:00:00Z"},
	}
	var last time.Time
	for _, sample := range samples {
		last, _ = time.Parse(time.RFC3339, sample.at)
		window := listeningWindow{oldestDay: sample.oldest}
		if sample.day != "" {
			window.records = []listeningRecord{{key: sample.day, trackID: "1", playedOn: sample.day}}
		}
		if err := store.saveListeningHistory(t.Context(), 42, window, last); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestLibrary(t, root)
	info, err := store.listeningHistoryStatus(t.Context(), 42)
	if err != nil || info.LastSuccess == nil || !info.LastSuccess.Equal(last) || info.From != "2026-12-01" || info.To != "2026-12-20" ||
		info.GapAfter != "2026-12-02" || info.GapBefore != "2026-12-19" {
		t.Fatalf("restored history and possible gap: %+v, %v", info, err)
	}
	if other, err := store.listeningHistoryStatus(t.Context(), 99); err != nil || other != (listeningHistoryStatus{}) {
		t.Fatalf("other account saw history: %+v, %v", other, err)
	}
}

func TestListeningHistorySharesCollectorAndResumesWithIndependentStatus(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	var historyCalls, step atomic.Int32
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "OAuth test-token" {
			t.Error("collector requests should use the same token")
		}
		switch r.URL.Path {
		case "/users/42/likes/tracks":
			return upstreamResult(200, `{"result":{"library":{"uid":42,"tracks":[]}}}`)
		case "/music-history":
			historyCalls.Add(1)
			switch step.Load() {
			case 0:
				return upstreamResult(200, groupedHistory)
			case 1:
				return upstreamResult(503, "")
			case 2:
				return upstreamResult(403, "")
			default:
				return upstreamResult(200, overlappingHistory)
			}
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			return upstreamResult(500, "")
		}
	})
	syncer, stop := openTestLikesSync(t, root, store, y, 45*time.Millisecond)
	a := &app{likesSync: syncer, sessions: map[string]*loginSession{"test": {uid: 42, token: "session-token", expiresAt: time.Now().Add(time.Hour)}}}
	handler := a.handler()
	call := func(method, path string, loggedIn bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/api/likes-sync"+path, nil)
		if loggedIn {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: "test"})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d (%s)", method, path, w.Code, want, w.Body)
		}
		return w
	}
	call("PUT", "/history", false, 401)
	call("PUT", "/history", true, 409)
	if err := syncer.enable(t.Context(), 42, likesCredential{Token: "test-token"}); err != nil {
		t.Fatal(err)
	}
	awaitSync(t, syncer, func(info likesSyncInfo) bool { return info.LastSuccess != nil })
	if historyCalls.Load() != 0 {
		t.Fatal("likes authorization alone enabled history")
	}
	call("PUT", "/history", true, 204)
	awaitSync(t, syncer, func(info likesSyncInfo) bool { return info.History.LastSuccess != nil })
	for i, code := range []string{syncProviderError, historyAccessDenied} {
		step.Store(int32(i + 1))
		status := awaitSync(t, syncer, func(info likesSyncInfo) bool { return info.History.Error == code })
		if !status.Enabled || status.Error != "" || status.History.LastSuccess == nil || status.History.From != "2026-12-01" {
			t.Fatalf("history failure affected likes or erased history: %+v", status)
		}
	}
	stop()
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	step.Store(3)
	store = openTestLibrary(t, root)
	syncer, _ = openTestLikesSync(t, root, store, y, time.Hour)
	a.likesSync = syncer
	awaitSync(t, syncer, func(info likesSyncInfo) bool {
		return info.History.Enabled && info.History.LastSuccess != nil && info.History.Error == ""
	})
	var count int
	if err := store.db.QueryRow(`SELECT count(*) FROM listening_history WHERE account_uid = 42`).Scan(&count); err != nil || count != 4 {
		t.Fatalf("overlap increased count or dropped old tracks: %d (%v)", count, err)
	}
	var info likesSyncInfo
	if err := json.Unmarshal(call("GET", "", true, 200).Body.Bytes(), &info); err != nil || info.History.From != "2026-12-01" || info.History.To != "2026-12-10" {
		t.Fatalf("bad status JSON: %+v, %v", info, err)
	}
	call("DELETE", "/history", true, 204)
	status := awaitSync(t, syncer, func(info likesSyncInfo) bool { return !info.Running && !info.History.Enabled })
	if !status.Enabled || status.History.LastSuccess == nil {
		t.Fatalf("disabling history affected likes or deleted old history: %+v", status)
	}
}

func TestListeningHistoryDisableCancelsInFlightWindow(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	started, canceled := make(chan struct{}), make(chan struct{})
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/users/42/likes/tracks":
			return upstreamResult(200, `{"result":{"library":{"uid":42,"tracks":[]}}}`)
		case "/music-history":
			close(started)
			<-r.Context().Done()
			close(canceled)
			return upstreamResult(200, groupedHistory) // Simulate a late valid response.
		default:
			return nil, errors.New("unexpected endpoint")
		}
	})
	syncer, _ := openTestLikesSync(t, root, store, y, time.Hour)
	if err := syncer.enable(t.Context(), 42, likesCredential{Token: "test-token"}); err != nil {
		t.Fatal(err)
	}
	if err := syncer.setHistoryEnabled(t.Context(), 42, true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	await := func(signal <-chan struct{}) {
		t.Helper()
		select {
		case <-signal:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	await(started)
	syncer.mu.Lock()
	worker := syncer.workers[42]
	syncer.mu.Unlock()
	if err := syncer.setHistoryEnabled(ctx, 42, false); err != nil {
		t.Fatal(err)
	}
	await(canceled)
	await(worker.done)
	assertSync(t, store, 42, historySource, time.Time{})
}
