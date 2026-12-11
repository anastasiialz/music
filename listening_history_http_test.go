package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHistoryPageRequiresSessionAndKeepsAccountBoundaries(t *testing.T) {
	store := openTestLibrary(t, t.TempDir())
	now := time.Now()
	newer, older := "2026-12-10", "2026-12-01"
	window := listeningWindow{oldestDay: older, records: []listeningRecord{
		{key: "older", trackID: "30", playedOn: older},
		{key: "repeat1", trackID: "20", playedOn: newer, source: "wave"},
		{key: "repeat2", trackID: "20", playedOn: newer, source: "wave"},
	}}
	for i := range historyPageSize - 1 {
		window.records = append(window.records, listeningRecord{
			key: strconv.Itoa(i), trackID: "10", playedOn: newer, source: "playlist",
		})
	}
	if err := store.saveListeningHistory(t.Context(), 42, window, now); err != nil {
		t.Fatal(err)
	}
	if err := store.saveListeningHistory(t.Context(), 99, listeningWindow{
		oldestDay: newer, records: []listeningRecord{{key: "repeat1", trackID: "99", playedOn: newer}},
	}, now); err != nil {
		t.Fatal(err)
	}
	catalogRequests := 0
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		catalogRequests++
		if r.URL.Path != "/tracks" || r.Method != "POST" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected catalog request: %s %s", r.Method, r.URL.Path)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		switch ids := r.Form.Get("track-ids"); ids {
		case "10,20":
			return upstreamResult(200, `{"result":[{"id":10,"title":"  A track  ",
				"albums":[{"coverUri":"avatars.yandex.net/get-music-content/1/album/%%","year":2022},{"releaseDate":"1989-05-06"}],
				"artists":[{"name":"A band"},{"name":"A band"}]}]}`)
		case "20,30", "99":
			return upstreamResult(503, "")
		default:
			t.Errorf("unexpected batch of track IDs: %q", ids)
			return upstreamResult(500, "")
		}
	})
	a := &app{libraryStore: store, yandex: y, sessions: map[string]*loginSession{
		"first":   {uid: 42, token: "test", expiresAt: now.Add(time.Hour)},
		"other":   {uid: 99, token: "test", expiresAt: now.Add(time.Hour)},
		"empty":   {uid: 100, token: "test", expiresAt: now.Add(time.Hour)},
		"expired": {uid: 42, token: "test", expiresAt: now.Add(-time.Hour)},
	}}
	handler := a.handler()
	call := func(session, query string, code int) historyPage {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/listening-history"+query, nil)
		if session != "" {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: session})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("HTTP %d; want %d and no-store: %s", w.Code, code, w.Body)
		}
		var page historyPage
		if code == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
				t.Fatal(err)
			}
		}
		return page
	}
	call("", "", 401)
	call("expired", "", 401)
	for _, invalid := range []string{"2026-02-30:1", "2026-12-10:0", "2026-12-10:-2", "invalid"} {
		call("first", "?before="+url.QueryEscape(invalid), 400)
	}
	empty := call("empty", "", 200)
	if empty.Entries == nil || len(empty.Entries) != 0 || empty.NextCursor != "" || catalogRequests != 0 {
		t.Fatalf("expected an empty list and no catalog request: %+v", empty)
	}
	first := call("first", "", 200)
	if len(first.Entries) != historyPageSize || first.NextCursor == "" {
		t.Fatalf("first page has %d entries and cursor %q", len(first.Entries), first.NextCursor)
	}
	for _, entry := range first.Entries[:historyPageSize-1] {
		if entry.ID != "10" || entry.Day != newer || entry.Source != "playlist" ||
			entry.Title != "A track" || strings.Join(entry.Artists, ",") != "A band" ||
			entry.CoverURL != "https://avatars.yandex.net/get-music-content/1/album/200x200" || entry.ReleaseYear != 1989 {
			t.Fatalf("unexpected catalog entry: %+v", entry)
		}
	}
	last := first.Entries[historyPageSize-1]
	if last.ID != "20" || last.Title != "" || last.Source != "wave" || last.CoverURL != "" || last.ReleaseYear != 0 {
		t.Fatalf("a track missing from the catalog must be retained: %+v", last)
	}
	more := call("first", "?before="+url.QueryEscape(first.NextCursor), 200)
	if len(more.Entries) != 2 || more.NextCursor != "" || more.Entries[0].ID != "20" ||
		more.Entries[0].Day != newer || more.Entries[1].ID != "30" || more.Entries[1].Day != older {
		t.Fatalf("following page must include the second repeat and the older day even if the catalog fails: %+v", more)
	}
	other := call("other", "", 200)
	if len(other.Entries) != 1 || other.Entries[0].ID != "99" || other.NextCursor != "" || catalogRequests != 3 {
		t.Fatalf("other account should see only its own listening: %+v", other)
	}
}

func TestHistoryTrackAIUsageUsesOnlyYandexCredits(t *testing.T) {
	calls := make(map[string]int)
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
			t.Fatalf("expected a public request for catalog credits: %s %s", r.Method, r.URL.Path)
		}
		calls[r.URL.Path]++
		switch r.URL.Path {
		case "/tracks/10/credits":
			return upstreamResult(200, `{"result":{"credits":[{"title":"Использование ИИ","value":"Возможно, трек создан с использованием ИИ"}]}}`)
		case "/tracks/20/credits":
			return upstreamResult(200, `{"result":{"credits":[{"title":"Исполнитель","value":"AI band"}]}}`)
		case "/tracks/30/credits":
			if calls[r.URL.Path] == 1 {
				return upstreamResult(503, "")
			}
			return upstreamResult(200, `{"result":{"credits":[{"title":" AI use ","value":"Track was partly made with AI"}]}}`)
		default:
			t.Fatalf("unexpected catalog request: %s", r.URL.Path)
			return nil, nil
		}
	})
	a := &app{yandex: y, sessions: map[string]*loginSession{
		"session": {uid: 42, token: "test", expiresAt: time.Now().Add(time.Hour)},
	}}
	handler := a.handler()
	check := func(id string, signedIn bool, status int, want string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/listening-history/ai/"+id, nil)
		if signedIn {
			req.AddCookie(&http.Cookie{Name: cookieName, Value: "session"})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("got HTTP %d, want %d: %s", w.Code, status, w.Body)
		}
		if status != http.StatusOK {
			return
		}
		var result struct{ Label string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Label != want {
			t.Fatalf("got label %q, want %q", result.Label, want)
		}
	}

	check("10", false, 401, "")
	check("invalid", true, 400, "")
	check("10", true, 200, "Возможно, трек создан с использованием ИИ")
	check("10:100", true, 200, "Возможно, трек создан с использованием ИИ")
	check("20", true, 200, "")
	check("20", true, 200, "")
	check("30", true, 502, "")
	check("30", true, 200, "Track was partly made with AI")
	if calls["/tracks/10/credits"] != 1 || calls["/tracks/20/credits"] != 1 || calls["/tracks/30/credits"] != 2 {
		t.Fatalf("unexpected catalog lookup counts: %v", calls)
	}
}
