package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestHistoryPeriodsRankTracksAcrossTheWholeYear(t *testing.T) {
	store := openTestLibrary(t, t.TempDir())
	var records []listeningRecord
	add := func(day, trackID string, count int) {
		for range count {
			records = append(records, listeningRecord{key: strconv.Itoa(len(records)), trackID: trackID, playedOn: day})
		}
	}
	add("2024-12-31", "70", 1)
	add("2026-01-03", "10", 2)
	add("2026-01-03", "30", 3)
	add("2026-01-04", "40", 3)
	add("2026-03-03", "10", 2)
	add("2026-03-03", "20", 3)
	now := time.Now()
	if err := store.saveListeningHistory(t.Context(), 42, listeningWindow{records: records}, now); err != nil {
		t.Fatal(err)
	}
	if err := store.saveListeningHistory(t.Context(), 99, listeningWindow{records: []listeningRecord{
		{key: "other", trackID: "99", playedOn: "2026-03-03"},
	}}, now); err != nil {
		t.Fatal(err)
	}

	catalogRequests := 0
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		catalogRequests++
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if got := r.Form.Get("track-ids"); r.URL.Path != "/tracks" || got != "10,20,30,70" {
			t.Fatalf("lookup should request only distinct leaders, got %s %q", r.URL.Path, got)
		}
		return upstreamResult(200, `{"result":[
			{"id":10,"title":"Year leader","coverUri":"avatars.yandex.net/get-music-content/1/track/%%",
				"albums":[{"coverUri":"avatars.yandex.net/get-music-content/2/other/%%"}]},
			{"id":20,"title":"March leader","coverUri":"https://untrusted.test/cover/%%",
				"albums":[{"coverUri":"//avatars.mds.yandex.net/get-music-content/3/album/%%"}]},
			{"id":30,"title":"January leader"}
		]}`)
	})
	a := &app{yandex: y, libraryStore: store, sessions: map[string]*loginSession{
		"main":  {uid: 42, token: "test", expiresAt: now.Add(time.Hour)},
		"empty": {uid: 43, token: "test", expiresAt: now.Add(time.Hour)},
	}}
	handler := a.handler()
	get := func(session string, code int) historyPeriods {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/listening-history/periods", nil)
		if session != "" {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: session})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("got HTTP %d, want %d and no-store: %s", w.Code, code, w.Body)
		}
		var overview historyPeriods
		if code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &overview); err != nil {
				t.Fatal(err)
			}
		}
		return overview
	}
	get("", http.StatusUnauthorized)
	empty := get("empty", http.StatusOK)
	if empty.Months == nil || empty.Years == nil || len(empty.Months)+len(empty.Years) != 0 || catalogRequests != 0 {
		t.Fatalf("empty history should not request metadata: %+v", empty)
	}
	overview := get("main", http.StatusOK)
	if len(overview.Years) != 2 || len(overview.Months) != 3 || catalogRequests != 1 {
		t.Fatalf("unexpected overview: %+v", overview)
	}
	assertRow := func(row historyPeriodSummary, period string, total int, id, title string, count int) {
		t.Helper()
		if row.Period != period || row.Records != total || row.Leader.ID != id || row.Leader.Title != title || row.Leader.Count != count {
			t.Fatalf("unexpected period %s: %+v", period, row)
		}
	}
	assertRow(overview.Months[0], "2024-12", 1, "70", "", 1)
	assertRow(overview.Months[1], "2026-01", 8, "30", "January leader", 3)
	assertRow(overview.Months[2], "2026-03", 5, "20", "March leader", 3)
	assertRow(overview.Years[0], "2024", 1, "70", "", 1)
	assertRow(overview.Years[1], "2026", 13, "10", "Year leader", 4)
	if got := overview.Years[1].Leader.CoverURL; got != "https://avatars.yandex.net/get-music-content/1/track/200x200" {
		t.Fatalf("expected the track cover first, got %q", got)
	}
	if got := overview.Months[2].Leader.CoverURL; got != "https://avatars.mds.yandex.net/get-music-content/3/album/200x200" {
		t.Fatalf("expected the album cover when the track cover is invalid, got %q", got)
	}
	if got := overview.Months[0].Leader.CoverURL; got != "" {
		t.Fatalf("expected no cover for a missing catalog item, got %q", got)
	}
}
