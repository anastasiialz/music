package main

import (
	"database/sql"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func openTestLibrary(t *testing.T, root string) *libraryStore {
	t.Helper()
	store, err := openLibraryStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.db.Close() })
	return store
}

func assertLikes(t *testing.T, store *libraryStore, uid int64, want map[string]time.Time) {
	t.Helper()
	got, err := loadActiveLikes(t.Context(), store.db, uid)
	if err != nil || !maps.EqualFunc(got, want, time.Time.Equal) {
		t.Fatalf("likes for account %d: got %v, want %v (error: %v)", uid, got, want, err)
	}
}

func assertSync(t *testing.T, store *libraryStore, uid int64, source string, want time.Time) {
	t.Helper()
	got, err := lastLibrarySync(t.Context(), store.db, uid, source)
	if err != nil || !got.Equal(want) {
		t.Fatalf("last sync for account %d, source %s: got %v, want %v (error: %v)", uid, source, got, want, err)
	}
}

func TestLibraryLikesSurviveRestartWithoutDuplicateEvents(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	first := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	addedAt := first.Add(-time.Nanosecond)
	second, third, fourth := first.Add(time.Hour), first.Add(2*time.Hour), first.Add(3*time.Hour)
	initial := librarySnapshot{accountUID: 42, saved: map[string]bool{"1": true, "2": true}, likedAt: map[string]time.Time{"1": addedAt}}
	withoutDates := librarySnapshot{accountUID: 42, saved: initial.saved}
	empty := librarySnapshot{accountUID: 42, saved: map[string]bool{}}
	other := librarySnapshot{accountUID: 99, saved: map[string]bool{"1": true}}
	for _, input := range []struct {
		snapshot librarySnapshot
		at       time.Time
	}{{initial, first}, {withoutDates, second}, {other, first}} {
		if err := store.saveLikes(t.Context(), input.snapshot, input.at); err != nil {
			t.Fatal(err)
		}
	}
	assertLikes(t, store, 42, map[string]time.Time{"1": addedAt, "2": {}})
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestLibrary(t, root)
	assertLikes(t, store, 42, map[string]time.Time{"1": addedAt, "2": {}})
	assertSync(t, store, 42, likesSource, second)
	if err := store.saveLikes(t.Context(), empty, third); err != nil {
		t.Fatal(err)
	}
	assertLikes(t, store, 42, nil)
	assertLikes(t, store, 99, map[string]time.Time{"1": {}})
	// A delayed response arrives after removal and cannot restore the old likes.
	if err := store.saveLikes(t.Context(), initial, second.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	assertLikes(t, store, 42, nil)
	readded := librarySnapshot{accountUID: 42, saved: map[string]bool{"1": true}}
	for range 2 {
		if err := store.saveLikes(t.Context(), readded, fourth); err != nil {
			t.Fatal(err)
		}
	}
	assertLikes(t, store, 42, map[string]time.Time{"1": {}})
	assertSync(t, store, 42, likesSource, fourth)
	assertSync(t, store, 99, likesSource, first)

	rows, err := store.db.QueryContext(t.Context(), `SELECT track_id, kind, observed_at_ns, occurred_at_ns, previous_sync_at_ns
		FROM library_like_events WHERE account_uid = ? ORDER BY observed_at_ns, track_id`, 42)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type event struct {
		id, kind           string
		observed           int64
		occurred, previous sql.NullInt64
	}
	var got []event
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.id, &e.kind, &e.observed, &e.occurred, &e.previous); err != nil {
			t.Fatal(err)
		}
		got = append(got, e)
	}
	want := []event{
		{"1", "added", first.UnixNano(), sql.NullInt64{Int64: addedAt.UnixNano(), Valid: true}, sql.NullInt64{}},
		{"2", "added", first.UnixNano(), sql.NullInt64{}, sql.NullInt64{}},
		{"1", "removed", third.UnixNano(), sql.NullInt64{}, sql.NullInt64{Int64: second.UnixNano(), Valid: true}},
		{"2", "removed", third.UnixNano(), sql.NullInt64{}, sql.NullInt64{Int64: second.UnixNano(), Valid: true}},
		{"1", "added", fourth.UnixNano(), sql.NullInt64{}, sql.NullInt64{}},
	}
	if err := rows.Err(); err != nil || !slices.Equal(got, want) {
		t.Fatalf("events: got %+v, want %+v (error: %v)", got, want, err)
	}
}

func TestLibraryMigrationKeepsSessionsAndMusicBrainz(t *testing.T) {
	root := filepath.Join(t.TempDir(), "existing # volume")
	sessions, err := openSessionStore(root)
	if err != nil {
		t.Fatal(err)
	}
	id := "test-session"
	now := time.Now()
	if err := sessions.save(id, "test-token", listenerProfile{}, now.Add(time.Hour), 0); err != nil {
		t.Fatal(err)
	}
	genres, err := openGenreStore(root, 42)
	if err != nil {
		t.Fatal(err)
	}
	if err := genres.save("test-track", "Jazz"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "library.sqlite")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	dsn := url.URL{Scheme: "file", Path: path}
	old, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(t.Context(), librarySchemaV1+`PRAGMA user_version = 1;
		INSERT INTO library_likes (account_uid, track_id, is_liked) VALUES (42, 'old-like', 1);
		INSERT INTO library_sync (account_uid, source, last_success_at_ns) VALUES (42, 'likes', 1);`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		store := openTestLibrary(t, root)
		var version int
		if err := store.db.QueryRowContext(t.Context(), `PRAGMA user_version`).Scan(&version); err != nil || version != len(libraryMigrations) {
			t.Fatalf("schema version = %d, err = %v", version, err)
		}
		snapshot, hasCatalog, err := store.savedLibrary(t.Context(), 42)
		if err != nil || hasCatalog || !snapshot.saved["old-like"] {
			t.Fatalf("v1 likes did not survive migration: %+v, catalog = %v, error = %v", snapshot, hasCatalog, err)
		}
		if err := store.db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if session := sessions.load(id, now); session == nil || session.token != "test-token" || session.uid != 0 {
		t.Fatal("existing session did not survive migration")
	}
	if genre, found, err := genres.lookup("test-track"); err != nil || !found || genre != "Jazz" {
		t.Fatalf("existing MusicBrainz cache: %q, %v, %v", genre, found, err)
	}
	info, err := os.Stat(filepath.Join(root, "library.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("database permissions = %o, want 600", info.Mode().Perm())
	}
}

func TestLibraryHistoryImportSurvivesRestartAndOverlaps(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	const uid = 42
	first := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	second := first.Add(time.Hour)
	exact := first.Add(-time.Hour)
	entries := []listeningRecord{
		{key: "a", trackID: "1", playedOn: "2026-01-02"},
		{key: "b", trackID: "1", playedOn: "2026-01-02", playedAt: exact, source: "test-source"},
	}
	if err := store.saveListeningHistory(t.Context(), uid, listeningWindow{records: entries}, first); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestLibrary(t, root)
	if err := store.saveListeningHistory(t.Context(), uid, listeningWindow{records: entries[1:]}, second); err != nil {
		t.Fatal(err)
	}
	if err := store.saveListeningHistory(t.Context(), uid, listeningWindow{records: entries}, first); err != nil {
		t.Fatal(err)
	}
	if err := store.saveListeningHistory(t.Context(), 99, listeningWindow{records: entries[:1]}, first); err != nil {
		t.Fatal(err)
	}
	invalid := []listeningRecord{
		{key: "c", trackID: "1", playedOn: "2026-01-02"},
		{key: "d", trackID: "1", playedOn: "invalid date"},
	}
	if err := store.saveListeningHistory(t.Context(), uid, listeningWindow{records: invalid}, second.Add(time.Hour)); err == nil {
		t.Fatal("malformed import was accepted")
	}
	assertSync(t, store, uid, historySource, second)
	assertSync(t, store, uid, likesSource, time.Time{})
	assertSync(t, store, 99, historySource, first)
	var count int
	if err := store.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM listening_history WHERE account_uid = ? AND track_id = '1'`, uid).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected two distinct listens after overlapping and failed imports: %d, %v", count, err)
	}
	for _, entry := range entries {
		var day, source string
		var timestamp sql.NullInt64
		err := store.db.QueryRowContext(t.Context(), `SELECT played_on, played_at_ns, play_source
			FROM listening_history WHERE account_uid = ? AND entry_key = ?`, uid, entry.key).Scan(&day, &timestamp, &source)
		if err != nil || day != entry.playedOn || source != entry.source || timestamp.Valid == entry.playedAt.IsZero() ||
			(timestamp.Valid && timestamp.Int64 != entry.playedAt.UnixNano()) {
			t.Fatalf("restored listen %q: day = %q, time = %+v, source = %q, error = %v", entry.key, day, timestamp, source, err)
		}
	}
}
