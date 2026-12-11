package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHistoryStatsUseAllSavedRecordsForTheAccount(t *testing.T) {
	store := openTestLibrary(t, t.TempDir())
	save := func(uid int64, when time.Time, oldest string, records []listeningRecord) {
		t.Helper()
		if err := store.saveListeningHistory(t.Context(), uid, listeningWindow{oldestDay: oldest, records: records}, when); err != nil {
			t.Fatal(err)
		}
	}
	save(42, time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC), "2025-12-31", []listeningRecord{
		{key: "previous year", trackID: "80", playedOn: "2025-12-31"},
		{key: "new year", trackID: "10", playedOn: "2026-01-01"},
		{key: "another day", trackID: "10", playedOn: "2026-01-10"},
	})
	march := []listeningRecord{
		{key: "first", trackID: "20", playedOn: "2026-03-01"},
		{key: "repeat", trackID: "20", playedOn: "2026-03-01"},
		{key: "next day", trackID: "20", playedOn: "2026-03-02"},
		{key: "another track", trackID: "30", playedOn: "2026-03-02"},
	}
	for i := range 52 {
		march = append(march, listeningRecord{key: strconv.Itoa(i), trackID: "50", playedOn: "2026-03-01"})
	}
	now := time.Now()
	save(42, time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC), "2026-03-01", march)
	save(99, now, "2026-03-02", []listeningRecord{{key: "first", trackID: "99", playedOn: "2026-03-02"}})

	var batches []string
	labelRequests := 0
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/genres" {
			labelRequests++
			return upstreamResult(200, `{"result":[{"id":"rock","title":"Рок из каталога"}]}`)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		ids := r.Form.Get("track-ids")
		batches = append(batches, ids)
		switch ids {
		case "20,30,50":
			return upstreamResult(200, `{"result":[
				{"id":20,"title":" Duo ","genre":"rock","albums":[{"genre":"pop"}],
					"artists":[{"id":1,"name":"A"},{"id":1,"name":"A"},{"id":2,"name":"B"}]},
				{"id":30,"title":"Solo","artists":[{"id":1,"name":"A","genres":["jazz"]}]}
			]}`)
		case "10,50":
			return upstreamResult(200, `{"result":[{"id":10,"title":"January","albums":[{"genre":"pop"}],"artists":[{"id":1,"name":"A"}]}]}`)
		case "99":
			return upstreamResult(503, "")
		default:
			t.Errorf("unexpected catalog batch %q", ids)
			return upstreamResult(500, "")
		}
	})
	a := &app{yandex: y, libraryStore: store, sessions: map[string]*loginSession{
		"mine":  {uid: 42, token: "test", expiresAt: now.Add(time.Hour)},
		"other": {uid: 99, token: "test", expiresAt: now.Add(time.Hour)},
	}}
	handler := a.handler()
	get := func(session, period string, code int) historyStats {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/listening-history/stats/"+period, nil)
		if session != "" {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: session})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("period %s: got HTTP %d, want %d and no-store: %s", period, w.Code, code, w.Body)
		}
		var stats historyStats
		if code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil {
				t.Fatal(err)
			}
		}
		return stats
	}

	get("", "2026", 401)
	for _, invalid := range []string{"2026-3", "2026-13", "2026-00", "2026-03-01", "0000"} {
		get("mine", invalid, 400)
	}
	empty := get("mine", "2026-02", 200)
	if empty.Records != 0 || empty.From != "" || empty.GapAfter != "2026-01-10" || empty.GapBefore != "2026-03-01" ||
		empty.Tracks == nil || empty.Artists == nil || empty.Genres == nil || len(batches) != 0 {
		t.Fatalf("expected an empty period overlapping the known gap: %+v", empty)
	}
	month := get("mine", "2026-03", 200)
	wantMonthTracks := []historyTrackRank{{ID: "50", Count: 52, Days: 1}, {ID: "20", Title: "Duo", Count: 3, Days: 2}, {ID: "30", Title: "Solo", Count: 1, Days: 1}}
	if month.Records != 56 || month.TrackCount != 3 || month.DayCount != 2 || month.From != "2026-03-01" || month.To != "2026-03-02" ||
		month.GapBefore != "" || !slices.Equal(month.Tracks, wantMonthTracks) {
		t.Fatalf("unexpected month stats: %+v", month)
	}
	year := get("mine", "2026", 200)
	wantArtists := []historyArtistRank{{namedCount{"A", 6}, 3}, {namedCount{"B", 3}, 1}}
	wantGenres := []namedCount{{unknownGenre, 52}, {"Рок из каталога", 3}, {"Поп", 2}, {"Джаз", 1}}
	if year.Records != 58 || year.TrackCount != 4 || year.DayCount != 4 || year.From != "2026-01-01" || year.To != "2026-03-02" ||
		year.GapAfter != empty.GapAfter || year.GapBefore != empty.GapBefore ||
		!slices.Equal(year.Genres, wantGenres) || !slices.Equal(year.Artists, wantArtists) || year.Tracks[2].ID != "10" {
		t.Fatalf("unexpected year stats: %+v", year)
	}
	other := get("other", "2026", 200)
	if other.Records != 1 || len(other.Tracks) != 1 || other.Tracks[0].ID != "99" ||
		!slices.Equal(other.Genres, []namedCount{{unknownGenre, 1}}) || other.GapAfter != "" {
		t.Fatalf("unexpected stats for the other account: %+v", other)
	}
	if !slices.Equal(batches, []string{"20,30,50", "10,50", "99"}) || labelRequests != 1 {
		t.Fatalf("catalog entries and labels should be reused: tracks %v, genres %d", batches, labelRequests)
	}
}

func TestHistoryTrackMetadataLoadsBatchesAndRetriesFailures(t *testing.T) {
	var ids []string
	for i := range 101 {
		ids = append(ids, strconv.Itoa(i+1))
	}
	var batchSizes []int
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		batch := strings.Split(r.Form.Get("track-ids"), ",")
		batchSizes = append(batchSizes, len(batch))
		if len(batchSizes) == 2 {
			return upstreamResult(503, "")
		}
		var tracks []string
		for _, id := range batch {
			tracks = append(tracks, fmt.Sprintf(`{"id":%q,"title":%q}`, id, "Track "+id))
		}
		return upstreamResult(200, `{"result":[`+strings.Join(tracks, ",")+`]}`)
	})
	a := &app{yandex: y}
	if result := a.historyTrackMetadata(t.Context(), ids); len(result) != 100 {
		t.Fatalf("successful batches must be retained when another batch fails, got %d tracks", len(result))
	}
	if result := a.historyTrackMetadata(t.Context(), ids); len(result) != 101 || result["101"].Title != "Track 101" {
		t.Fatalf("failed batch should be retried, got %d tracks", len(result))
	}
	if !slices.Equal(batchSizes, []int{100, 1, 1}) {
		t.Fatalf("expected to retry only missing metadata: %v", batchSizes)
	}
}
