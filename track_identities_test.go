package main

import (
	"net/http"
	"slices"
	"testing"
	"time"
)

func TestTrackIdentitiesMigrateAndSurviveNewLikesSnapshots(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	ctx := t.Context()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	snapshot := librarySnapshot{
		accountUID: 42,
		saved:      map[string]bool{"10": true},
		likedAt:    map[string]time.Time{"10": at},
		tracks:     []track{{ID: "10", Title: " Last release ", Artists: []artist{{ID: "1", Name: " A band "}}}},
	}
	if err := store.saveLikes(ctx, snapshot, at); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `DROP TABLE collection_references; DROP TABLE collection_credits; DROP TABLE collection_catalog;
		DROP TABLE track_identities; PRAGMA user_version = 3;`); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestLibrary(t, root)
	snapshot.tracks = []track{}
	if err := store.saveLikes(ctx, snapshot, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	saved, _, err := store.savedLibrary(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	month := saved.reportForMonth(at.Add(-time.Hour))
	if len(month.Entries) != 1 || month.Entries[0].Title != "Last release" ||
		!slices.Equal(month.Entries[0].Artists, []string{"A band"}) {
		t.Fatalf("likes list lost its saved track identity: %+v", month.Entries)
	}
	snapshot.saved = map[string]bool{}
	if err := store.saveLikes(ctx, snapshot, at.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	stored, err := store.trackIdentities(ctx, []string{"10"})
	if err != nil || stored["10"].Title != "Last release" || len(stored["10"].Artists) != 1 || stored["10"].Artists[0].Name != "A band" {
		t.Fatalf("identity did not survive the track leaving current likes: %+v, %v", stored, err)
	}
}

func TestBackfillPreservesHistoryAndLikesIdentitiesOffline(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	ctx := t.Context()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if err := store.saveListeningHistory(ctx, 42, listeningWindow{
		records: []listeningRecord{{key: "old", trackID: "20", playedOn: "2026-12-01"}},
	}, at); err != nil {
		t.Fatal(err)
	}
	if err := store.saveLikes(ctx, librarySnapshot{
		accountUID: 42, saved: map[string]bool{"30": true}, likedAt: map[string]time.Time{"30": at},
	}, at); err != nil {
		t.Fatal(err)
	}
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if ids := r.Form.Get("track-ids"); ids != "20,30" {
			t.Fatalf("backfill did not cover both sources: %s", ids)
		}
		return upstreamResult(200, `{"result":[
			{"id":20,"title":"First version","artists":[{"id":2,"name":"History band"}]},
			{"id":30,"title":"Favorite","artists":[{"id":3,"name":"Likes band"}]}
		]}`)
	})
	if err := store.backfillTrackIdentities(ctx, y); err != nil {
		t.Fatal(err)
	}
	newer := time.Now().Add(time.Second)
	if err := store.saveTrackIdentities(ctx, []track{{ID: "20", Title: "Corrected title"}}, newer); err != nil {
		t.Fatal(err)
	}
	if err := store.saveTrackIdentities(ctx, []track{{ID: "20", Title: "Stale title", Artists: []artist{{Name: "Stale credit"}}}}, at); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestLibrary(t, root)
	a := &app{libraryStore: store, yandex: mockYandex(func(_ *http.Request) (*http.Response, error) {
		return upstreamResult(503, "")
	})}
	page, err := store.historyPage(ctx, 42, historyCursor{})
	if err != nil {
		t.Fatal(err)
	}
	a.enrichHistoryPage(ctx, page.Entries)
	if row := page.Entries[0]; row.Title != "Corrected title" || !slices.Equal(row.Artists, []string{"History band"}) {
		t.Fatalf("history lost its saved metadata offline: %+v", row)
	}
	liked, _, err := store.savedLibrary(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	month := liked.reportForMonth(at.Add(-time.Hour))
	if len(month.Entries) != 1 || month.Entries[0].Title != "Favorite" || !slices.Equal(month.Entries[0].Artists, []string{"Likes band"}) {
		t.Fatalf("likes lost saved metadata offline: %+v", month.Entries)
	}
}
