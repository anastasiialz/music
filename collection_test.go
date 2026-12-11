package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCollectionReadsSavedCardsThroughCatalogFailures(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	likes := `{"result":{"library":{"tracks":[{"id":1},{"id":2},{"id":3},{"id":4}]}}}`
	catalog := `{"result":[
		{"id":1,"available":true,"title":"Original","artists":[{"id":10,"name":"Artist"},{"id":10,"name":"Artist"},
		 {"id":99,"name":" "},{"name":"Guest"}],
		 "albums":[{"id":20,"title":"Album","year":1998,"coverUri":"avatars.yandex.net/album/%%"}]},
		{"id":2,"available":true,"title":"Removed"},
		{"id":3,"available":true,"title":"Unlisted"}]}`
	removed := `{"result":[{"id":2,"available":false}]}`
	code := 200
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/users/42/likes/tracks":
			return upstreamResult(200, likes)
		case "/tracks":
			if r.FormValue("track-ids") == "2,3" {
				return upstreamResult(200, removed)
			}
			return upstreamResult(code, catalog)
		case "/genres":
			return upstreamResult(200, `{"result":[{"id":"jazz","title":"Тестовый джаз"}]}`)
		default:
			t.Fatalf("unexpected request to %s", r.URL.Path)
			return nil, nil
		}
	})
	a := &app{libraryStore: store, yandex: y, sessions: map[string]*loginSession{
		"owner": {uid: 42, token: "test", expiresAt: time.Now().Add(time.Hour)},
		"other": {uid: 99, token: "test", expiresAt: time.Now().Add(time.Hour)},
		"first": {uid: 1, token: "test", expiresAt: time.Now().Add(time.Hour)},
	}}
	call := collectionRequester(t, a)
	const path = "/api/collection/tracks"
	call("GET", path, "", 401)
	if got := collectionRows(t, call("GET", path, "first", 200)); len(got) != 0 {
		t.Fatalf("expected an empty collection for a new account, got %v", got)
	}
	call("POST", "/api/stats/refresh", "owner", 200)
	first := collectionRows(t, call("GET", path, "owner", 200))
	checkCollectionRow(t, first["1"], map[string]any{
		"title": "Original", "releaseYear": float64(1998), "coverUrl": "https://avatars.yandex.net/album/200x200",
		"availability": "available", "liked": true, "aiState": "unknown",
		"artists": []any{map[string]any{"id": "10", "name": "Artist"}, map[string]any{"name": "Guest"}},
		"album":   map[string]any{"id": "20", "name": "Album"}, "changed": nil, "missing": nil, "saved": nil,
	})
	checkCollectionRow(t, first["4"], map[string]any{"liked": true, "availability": "unknown", "missing": []any{"card"}})
	likes = `{"result":{"library":{"tracks":[{"id":1},{"id":4}]}}}`
	catalog = `{"result":[{"id":1,"title":"Corrected","genre":"jazz","available":true}]}`
	call("POST", "/api/stats/refresh", "owner", 200)
	rows := collectionRows(t, call("GET", path, "owner", 200))
	checkCollectionRow(t, rows["1"], map[string]any{
		"title": "Corrected", "missing": []any{"artists"}, "saved": []any{"artists", "album", "cover", "year"}, "changed": true,
	})
	checkCollectionRow(t, rows["2"], map[string]any{
		"title": "Removed", "liked": false, "availability": "unavailable", "saved": []any{"title"}, "changed": true,
	})
	checkCollectionRow(t, rows["3"], map[string]any{"title": "Unlisted", "liked": false, "availability": "unknown"})
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	a.libraryStore = openTestLibrary(t, root)
	likes = `{"result":{"library":{"tracks":[{"id":1}]}}}`
	code = 503
	var dashboard timelineOverview
	if err := json.Unmarshal(call("POST", "/api/stats/refresh", "owner", 200), &dashboard); err != nil {
		t.Fatal(err)
	}
	if dashboard.Tracks != 1 || dashboard.MissingTracks != 0 {
		t.Fatalf("expected updated likes and retained dashboard metadata during the outage: %+v", dashboard)
	}
	foundGenre := false
	for _, genre := range dashboard.Genres {
		if genre.Name == "Тестовый джаз" && genre.Count == 1 {
			foundGenre = true
		}
	}
	if !foundGenre {
		t.Fatalf("catalog outage lost the saved genre: %+v", dashboard.Genres)
	}
	rows = collectionRows(t, call("GET", path, "owner", 200))
	checkCollectionRow(t, rows["1"], map[string]any{
		"title": "Corrected", "availability": "unknown", "missing": []any{"card"}, "changed": true,
		"saved": []any{"title", "artists", "album", "cover", "year"},
	})
	checkCollectionRow(t, rows["2"], map[string]any{"title": "Removed", "liked": false, "availability": "unavailable", "availabilitySaved": true})
	checkCollectionRow(t, rows["4"], map[string]any{"liked": false, "availability": "unknown", "changed": nil})
	if got := collectionRows(t, call("GET", path, "other", 200)); len(got) != 0 {
		t.Fatalf("collection leaked between accounts: %v", got)
	}
}

func TestCollectionDetectsIsolatedCatalogChanges(t *testing.T) {
	now := time.Now()
	store := openTestLibrary(t, t.TempDir())
	snapshot := librarySnapshot{accountUID: 42, saved: make(map[string]bool)}
	next := snapshot
	yes, no := true, false
	for index, update := range []func(*track){
		func(t *track) { t.Title = "New title" },
		func(t *track) { t.Artists = []artist{{ID: "2", Name: "New artist"}} },
		func(t *track) { t.Artists = nil },
		func(t *track) { t.Albums = []trackAlbum{{ID: "30", Title: "New album", Year: 2000}} },
		func(t *track) { t.Albums = []trackAlbum{{ID: "10", Title: "Album", Year: 2001}} },
		func(t *track) { t.CoverURI = "avatars.yandex.net/other/%%" },
		func(t *track) { t.Available = &no },
		func(t *track) { t.Title = "  Same title  " },
		func(t *track) { t.Artists = []artist{{Name: "Changed artist"}} },
		func(t *track) { t.Available = &no },
	} {
		id := strconv.Itoa(index + 1)
		snapshot.saved[id] = true
		item := track{ID: catalogID(id), Title: "Same title", Available: &yes,
			CoverURI: "avatars.yandex.net/original/%%", Artists: []artist{{ID: "1", Name: "Artist"}},
			Albums: []trackAlbum{{ID: "10", Title: "Album", Year: 2000}}}
		switch id {
		case "9":
			item = track{ID: item.ID, Artists: item.Artists}
		case "10":
			item = track{ID: item.ID, Available: item.Available}
		}
		snapshot.tracks = append(snapshot.tracks, item)
		update(&item)
		next.tracks = append(next.tracks, item)
	}
	if err := store.saveLikes(t.Context(), snapshot, now); err != nil {
		t.Fatal(err)
	}
	if err := store.saveLikes(t.Context(), next, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	a := &app{libraryStore: store, sessions: map[string]*loginSession{
		"owner": {uid: 42, token: "test", expiresAt: now.Add(time.Hour)},
	}}
	rows := collectionRows(t, collectionRequester(t, a)("GET", "/api/collection/tracks", "owner", 200))
	for id := 1; id <= 7; id++ {
		checkCollectionRow(t, rows[strconv.Itoa(id)], map[string]any{"changed": true})
	}
	checkCollectionRow(t, rows["8"], map[string]any{"changed": nil})
	checkCollectionRow(t, rows["9"], map[string]any{"changed": true})
	checkCollectionRow(t, rows["10"], map[string]any{"changed": true})
	checkCollectionRow(t, rows["3"], map[string]any{"saved": []any{"artists"},
		"artists": []any{map[string]any{"id": "1", "name": "Artist"}}})
}

func TestCollectionKeepsPersonalUploadCardsPerAccount(t *testing.T) {
	const upload = "c676f738-f1d5-4c74-ad0e-dd8af5662822"
	const otherUpload = "7d49dc7c-0db2-43df-ac3d-81c65286838a"
	const path = "/api/collection/tracks"
	root := t.TempDir()
	store := openTestLibrary(t, root)
	var removed, offline bool
	var uploadRequests int
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/users/42/likes/tracks":
			if removed {
				return upstreamResult(200, `{"result":{"library":{"tracks":[{"id":10},{"id":"`+otherUpload+`"}]}}}`)
			}
			return upstreamResult(200, `{"result":{"library":{"tracks":[{"id":10,"albumId":20},{"id":"`+upload+`","albumId":30},{"id":"`+otherUpload+`"}]}}}`)
		case "/users/99/likes/tracks":
			return upstreamResult(200, `{"result":{"library":{"tracks":[{"id":"`+upload+`"}]}}}`)
		case "/genres":
			return upstreamResult(200, `{"result":[]}`)
		case "/tracks":
			ids := r.FormValue("track-ids")
			switch r.Header.Get("Authorization") {
			case "OAuth owner-token":
				uploadRequests++
				if ids != upload+","+otherUpload && ids != otherUpload+","+upload {
					t.Errorf("unexpected authorized track IDs: %q", ids)
				}
				if offline {
					return upstreamResult(503, "")
				}
				return upstreamResult(200, `{"result":[
					{"id":"`+upload+`","title":"Private recording","ugcArtistName":" First artist ; Guest artist ; ","trackSource":"UGC"},
					{"id":"`+otherUpload+`","title":"Second recording","ugcArtistName":"Raw artist","artists":[{"id":12,"name":"Catalog artist"}]}
				]}`)
			case "OAuth other-token":
				if ids != upload {
					t.Errorf("unexpected IDs for the other account: %q", ids)
				}
				return upstreamResult(200, `{"result":[{"id":"`+upload+`","error":"not-found"}]}`)
			case "":
				if ids != "10:20" && ids != "10" {
					t.Errorf("unexpected unauthenticated track IDs: %q", ids)
				}
				return upstreamResult(200, `{"result":[{"id":10,"title":"Public track"}]}`)
			default:
				t.Fatal("unexpected credentials for the catalog request")
				return nil, nil
			}
		default:
			t.Fatalf("unexpected request to %s", r.URL.Path)
			return nil, nil
		}
	})
	a := &app{libraryStore: store, yandex: y, sessions: map[string]*loginSession{
		"owner": {uid: 42, token: "owner-token", expiresAt: time.Now().Add(time.Hour)},
		"other": {uid: 99, token: "other-token", expiresAt: time.Now().Add(time.Hour)},
	}}
	// Older versions saved the public catalog's not-found reply as a bare ID.
	snapshot := librarySnapshot{accountUID: 42, saved: map[string]bool{upload: true}, tracks: []track{{ID: upload}}}
	if err := store.saveLikes(t.Context(), snapshot, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	call := collectionRequester(t, a)
	call("POST", "/api/stats/refresh", "owner", 200)
	ownerRows := collectionRows(t, call("GET", path, "owner", 200))
	checkCollectionRow(t, ownerRows[upload], map[string]any{
		"title": "Private recording", "liked": true, "changed": nil, "missing": nil, "uploaded": true,
		"artists": []any{map[string]any{"name": "First artist"}, map[string]any{"name": "Guest artist"}},
	})
	checkCollectionRow(t, ownerRows[otherUpload], map[string]any{
		"title": "Second recording", "artists": []any{map[string]any{"id": "12", "name": "Catalog artist"}}, "uploaded": nil,
	})
	checkCollectionRow(t, ownerRows["10"], map[string]any{"title": "Public track"})

	call("POST", "/api/stats/refresh", "other", 200)
	otherRows := collectionRows(t, call("GET", path, "other", 200))
	checkCollectionRow(t, otherRows[upload], map[string]any{"title": nil, "artists": nil, "uploaded": nil, "missing": []any{"card"}})

	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	a.libraryStore = openTestLibrary(t, root)
	removed, offline = true, true
	call("POST", "/api/stats/refresh", "owner", 200)
	ownerRows = collectionRows(t, call("GET", path, "owner", 200))
	checkCollectionRow(t, ownerRows[upload], map[string]any{
		"title": "Private recording", "liked": false, "changed": nil, "uploaded": true, "saved": []any{"title", "artists"},
	})
	checkCollectionRow(t, ownerRows[otherUpload], map[string]any{
		"title": "Second recording", "liked": true, "saved": []any{"title", "artists"},
	})
	if uploadRequests != 2 {
		t.Fatalf("expected one authorized lookup per refresh, got %d", uploadRequests)
	}
}

func TestCollectionReadsAICreditsOfflineAfterRestart(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	now := time.Now()
	err := store.saveLikes(t.Context(), librarySnapshot{accountUID: 42, saved: map[string]bool{
		"1": true, "2": true, "3": true, "4": true, "5": true, "6": true, "7": true,
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	replies := map[string]string{
		"/tracks/1/credits": `{"result":{"credits":[{"title":"Использование ИИ","value":"Трек полностью создан с использованием ИИ"}]}}`,
		"/tracks/2/credits": `{"result":{"credits":[{"title":"AI use","value":"Track was partly made with AI"}]}}`,
		"/tracks/3/credits": `{"result":{"credits":[{"title":"Использование ИИ","value":"Возможно, трек создан с использованием ИИ"}]}}`,
		"/tracks/4/credits": `{"result":{"credits":[]}}`,
		"/tracks/6/credits": `{"result":{"credits":[{"title":"Использование ИИ","value":"Другая метка"}]}}`,
		"/tracks/7/credits": `{"result":{}}`,
	}
	requests := 0
	a := &app{libraryStore: store, yandex: mockYandex(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Header.Get("Authorization") != "" {
			t.Fatal("credits request sent a token")
		}
		if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) < 2*time.Second {
			t.Fatal("credits request had no time to receive a catalog response")
		}
		if reply, ok := replies[r.URL.Path]; ok {
			return upstreamResult(200, reply)
		}
		return upstreamResult(503, "")
	}), sessions: map[string]*loginSession{"owner": {uid: 42, token: "test", expiresAt: now.Add(time.Hour)}}}
	for i, want := range []time.Duration{1, 1, 1, 1, 10, 1, 10, 30} {
		if delay, err := a.refreshCollectionCredit(t.Context(), now); err != nil || delay != want*time.Second {
			t.Fatalf("credits step %d: delay %s, want %s (%v)", i, delay, want*time.Second, err)
		}
	}
	if requests != 7 {
		t.Fatalf("wanted one lookup per track without immediate retries, got %d", requests)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	a.libraryStore = openTestLibrary(t, root)
	rows := collectionRows(t, collectionRequester(t, a)("GET", "/api/collection/tracks", "owner", 200))
	for id, state := range map[string]string{"1": "full", "2": "partial", "3": "possible", "4": "none", "5": "unknown", "6": "other", "7": "unknown"} {
		checkCollectionRow(t, rows[id], map[string]any{"aiState": state})
	}
	checkCollectionRow(t, rows["2"], map[string]any{"aiLabel": "Track was partly made with AI"})
	if requests != 7 {
		t.Fatal("reading saved collection called the catalog")
	}
	delete(replies, "/tracks/4/credits")
	for range 7 {
		if _, err := a.refreshCollectionCredit(t.Context(), now.Add(8*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	rows = collectionRows(t, collectionRequester(t, a)("GET", "/api/collection/tracks", "owner", 200))
	checkCollectionRow(t, rows["4"], map[string]any{"aiState": "none"})
}

func TestCollectionMigratesCatalogAndDoesNotTreatAnEmptyResultAsAChange(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	now := time.Now()
	item := track{ID: "1", Title: "Migrated track", Albums: []trackAlbum{{Title: "Migrated album", Year: 1995}}}
	snapshot := librarySnapshot{accountUID: 42, saved: map[string]bool{"1": true}, tracks: []track{item}}
	if err := store.saveLikes(t.Context(), snapshot, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `DROP TABLE collection_references; DROP TABLE collection_credits;
		DROP TABLE collection_catalog; PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestLibrary(t, root)
	a := &app{libraryStore: store, sessions: map[string]*loginSession{
		"owner": {uid: 42, token: "test", expiresAt: now.Add(time.Hour)},
	}}
	call := collectionRequester(t, a)
	const path = "/api/collection/tracks"
	rows := collectionRows(t, call("GET", path, "owner", 200))
	checkCollectionRow(t, rows["1"], map[string]any{
		"title": "Migrated track", "releaseYear": float64(1995), "missing": []any{"artists"}, "saved": nil, "changed": nil,
	})
	snapshot.tracks = nil
	if err := store.saveLikes(t.Context(), snapshot, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	rows = collectionRows(t, call("GET", path, "owner", 200))
	checkCollectionRow(t, rows["1"], map[string]any{
		"title": "Migrated track", "releaseYear": float64(1995), "missing": []any{"card"},
		"saved": []any{"title", "album", "year"}, "availability": "unknown", "changed": nil,
	})
	available, unavailable := true, false
	item.Available = &available
	item.Albums[0].ID = "100"
	snapshot.tracks = []track{item}
	if err := store.saveLikes(t.Context(), snapshot, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	rows = collectionRows(t, call("GET", path, "owner", 200))
	checkCollectionRow(t, rows["1"], map[string]any{
		"title": "Migrated track", "changed": nil, "saved": nil, "availability": "available",
		"album": map[string]any{"id": "100", "name": "Migrated album"},
	})
	snapshot.tracks[0].Available = &unavailable
	if err := store.saveLikes(t.Context(), snapshot, now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	rows = collectionRows(t, call("GET", path, "owner", 200))
	checkCollectionRow(t, rows["1"], map[string]any{"availability": "unavailable", "changed": true})
}

func TestCollectionMigrationFitsStartupDeadlineForLargeLibrary(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	const tracks = 2000
	snapshot := librarySnapshot{accountUID: 42, saved: make(map[string]bool, tracks)}
	title := strings.Repeat("Synthetic catalog metadata ", 64)
	for index := 1; index <= tracks; index++ {
		id := strconv.Itoa(index)
		snapshot.saved[id] = true
		snapshot.tracks = append(snapshot.tracks, track{ID: catalogID(id), Title: title})
	}
	if err := store.saveLikes(t.Context(), snapshot, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `DROP TABLE collection_references; DROP TABLE collection_credits;
		DROP TABLE collection_catalog; PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	migrated := openTestLibrary(t, root)
	var count int
	if err := migrated.db.QueryRowContext(t.Context(), `SELECT count(*) FROM collection_catalog`).Scan(&count); err != nil || count != tracks {
		t.Fatalf("migrated %d of %d catalog cards: %v", count, tracks, err)
	}
}

func TestCollectionCreditWorkerIndexesSavedTracksAndStops(t *testing.T) {
	store := openTestLibrary(t, t.TempDir())
	now := time.Now()
	if err := store.saveLikes(t.Context(), librarySnapshot{accountUID: 42, saved: map[string]bool{"21": true}}, now); err != nil {
		t.Fatal(err)
	}
	a := &app{libraryStore: store, yandex: mockYandex(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/tracks/21/credits" {
			t.Errorf("unexpected credits URL %s", r.URL.Path)
		}
		return upstreamResult(200, `{"result":{"credits":[]}}`)
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runCollectionCredits(ctx)
	}()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		rows, err := store.collectionRows(ctx, 42)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 && rows[0].AIState == "none" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("worker did not index the saved credits")
		case <-ticker.C:
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop on cancellation")
	}
}

func collectionRequester(t *testing.T, a *app) func(string, string, string, int) []byte {
	t.Helper()
	handler := a.handler()
	return func(method, path, session string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		if session != "" {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: session})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: HTTP %d, want %d + no-store: %s", method, path, w.Code, want, w.Body)
		}
		return w.Body.Bytes()
	}
}

func collectionRows(t *testing.T, data []byte) map[string]map[string]any {
	t.Helper()
	var response struct{ Entries []map[string]any }
	if err := json.Unmarshal(data, &response); err != nil || response.Entries == nil {
		t.Fatalf("missing collection entries: %v, %s", err, data)
	}
	rows := make(map[string]map[string]any)
	for _, entry := range response.Entries {
		rows[entry["id"].(string)] = entry
	}
	return rows
}

func checkCollectionRow(t *testing.T, entry, want map[string]any) {
	t.Helper()
	for key, value := range want {
		if !reflect.DeepEqual(entry[key], value) {
			t.Errorf("track %q, %s = %v; want %v", entry["id"], key, entry[key], value)
		}
	}
}
