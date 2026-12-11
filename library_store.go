package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/001_library.sql
var librarySchemaV1 string

//go:embed migrations/002_likes_sync.sql
var librarySchemaV2 string

//go:embed migrations/003_listening_history.sql
var librarySchemaV3 string

//go:embed migrations/004_track_identities.sql
var librarySchemaV4 string

//go:embed migrations/005_collection.sql
var librarySchemaV5 string

//go:embed migrations/006_collection_references.sql
var librarySchemaV6 string

// The index plus one is the on-disk schema version. Append new migrations.
var libraryMigrations = []string{librarySchemaV1, librarySchemaV2, librarySchemaV3, librarySchemaV4, librarySchemaV5, librarySchemaV6}

type libraryStore struct {
	db               *sql.DB
	identityBackfill chan struct{}
}

func openLibraryStore(root string) (*libraryStore, error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(filepath.Join(root, "library.sqlite"))
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)"},
		"_txlock": {"immediate"},
	}.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := migrateLibrary(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &libraryStore{db: db, identityBackfill: make(chan struct{}, 1)}, nil
}

func migrateLibrary(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > len(libraryMigrations) {
		return fmt.Errorf("unsupported library database schema version %d", version)
	}
	for version < len(libraryMigrations) {
		if _, err := tx.ExecContext(ctx, libraryMigrations[version]); err != nil {
			return fmt.Errorf("library migration %d: %w", version+1, err)
		}
		if version == 3 {
			if err := seedTrackIdentities(ctx, tx); err != nil {
				return fmt.Errorf("initialize track identities: %w", err)
			}
		}
		version++
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, version)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const (
	likesSource   = "likes"
	historySource = "listening_history"
)

type libraryReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func lastLibrarySync(ctx context.Context, db libraryReader, uid int64, source string) (time.Time, error) {
	var nanos int64
	err := db.QueryRowContext(ctx, `SELECT last_success_at_ns FROM library_sync WHERE account_uid = ? AND source = ?`, uid, source).Scan(&nanos)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return time.Unix(0, nanos).UTC(), err
}

func updateLibrarySync(ctx context.Context, tx *sql.Tx, uid int64, source string, syncedAt time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO library_sync (account_uid, source, last_success_at_ns) VALUES (?, ?, ?)
		ON CONFLICT (account_uid, source) DO UPDATE SET last_success_at_ns = excluded.last_success_at_ns
		WHERE library_sync.last_success_at_ns < excluded.last_success_at_ns`, uid, source, syncedAt.UnixNano())
	return err
}

// A zero value for an active track means Yandex did not report when it was liked.
func loadActiveLikes(ctx context.Context, db libraryReader, uid int64) (map[string]time.Time, error) {
	rows, err := db.QueryContext(ctx, `SELECT track_id, added_at_ns FROM library_likes WHERE account_uid = ? AND is_liked = 1`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	active := make(map[string]time.Time)
	for rows.Next() {
		var id string
		var added sql.NullInt64
		if err := rows.Scan(&id, &added); err != nil {
			return nil, err
		}
		active[id] = time.Time{}
		if added.Valid {
			active[id] = time.Unix(0, added.Int64).UTC()
		}
	}
	return active, rows.Err()
}

func sqliteTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixNano()
}

type libraryCatalog struct {
	Tracks []track           `json:"tracks"`
	Genres map[string]string `json:"genres"`
}

func readLibraryCatalog(ctx context.Context, db libraryReader, uid int64) (libraryCatalog, bool, error) {
	var catalog libraryCatalog
	var data []byte
	err := db.QueryRowContext(ctx, `SELECT data FROM library_catalog WHERE account_uid = ?`, uid).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return catalog, false, nil
	}
	if err != nil {
		return catalog, false, err
	}
	err = json.Unmarshal(data, &catalog)
	return catalog, true, err
}

// savedLibrary reads likes and metadata from the same committed snapshot.
// An old database can have likes but no cached catalog until the next import.
func (s *libraryStore) savedLibrary(ctx context.Context, uid int64) (librarySnapshot, bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return librarySnapshot{}, false, err
	}
	defer tx.Rollback()
	last, err := lastLibrarySync(ctx, tx, uid, likesSource)
	if err != nil || last.IsZero() {
		return librarySnapshot{}, false, err
	}
	likes, err := loadActiveLikes(ctx, tx, uid)
	if err != nil {
		return librarySnapshot{}, false, err
	}
	catalog, found, err := readLibraryCatalog(ctx, tx, uid)
	if err != nil {
		return librarySnapshot{}, false, err
	}
	identities, err := readTrackIdentities(ctx, tx, `SELECT i.track_id, i.title, i.artists
		FROM library_likes l JOIN track_identities i ON i.track_id = l.track_id
		WHERE l.account_uid = ? AND l.is_liked = 1`, uid)
	if err != nil {
		return librarySnapshot{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return librarySnapshot{}, false, err
	}
	return catalog.snapshot(uid, likes, identities), found, nil
}

func (catalog libraryCatalog) snapshot(uid int64, likes map[string]time.Time, identities map[string]track) librarySnapshot {
	for i, item := range catalog.Tracks {
		id := string(item.ID)
		catalog.Tracks[i] = item.withSavedIdentity(identities[id])
		delete(identities, id)
	}
	for _, item := range identities {
		catalog.Tracks = append(catalog.Tracks, item)
	}
	snapshot := librarySnapshot{accountUID: uid, tracks: catalog.Tracks, genreLabels: catalog.Genres,
		saved: make(map[string]bool, len(likes)), likedAt: make(map[string]time.Time, len(likes))}
	for id, added := range likes {
		snapshot.saved[id] = true
		if !added.IsZero() {
			snapshot.likedAt[id] = added
		}
	}
	snapshot.stats = summarize(snapshot.tracks, snapshot.saved, snapshot.genreLabels)
	return snapshot
}

// Keep the dashboard's saved metadata when a catalog batch fails, without
// recording it as a fresh catalog observation in the track list.
func dashboardCatalog(ctx context.Context, tx *sql.Tx, snapshot librarySnapshot) (libraryCatalog, error) {
	catalog := libraryCatalog{Tracks: snapshot.tracks, Genres: snapshot.genreLabels}
	if len(snapshot.failedCatalog) == 0 {
		return catalog, nil
	}
	previous, _, err := readLibraryCatalog(ctx, tx, snapshot.accountUID)
	if err != nil {
		return catalog, err
	}
	if catalog.Genres == nil {
		catalog.Genres = previous.Genres
	}
	for _, item := range previous.Tracks {
		if snapshot.failedCatalog[string(item.ID)] {
			catalog.Tracks = append(catalog.Tracks, item)
		}
	}
	return catalog, nil
}

// saveLikes only accepts complete snapshots. An empty snapshot is meaningful,
// while a nil saved map indicates that no snapshot was loaded.
func (s *libraryStore) saveLikes(ctx context.Context, snapshot librarySnapshot, observedAt time.Time) error {
	uid := snapshot.accountUID
	if uid <= 0 || snapshot.saved == nil || observedAt.IsZero() {
		return errors.New("invalid likes snapshot")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	previous, err := lastLibrarySync(ctx, tx, uid, likesSource)
	if err != nil {
		return err
	}
	if !observedAt.After(previous) {
		return nil // A delayed request must not undo a newer snapshot.
	}
	if err := writeTrackIdentities(ctx, tx, snapshot.tracks, observedAt); err != nil {
		return err
	}
	if err := writeLikeEvents(ctx, tx, snapshot, previous, observedAt); err != nil {
		return err
	}
	if err := writeCollectionCards(ctx, tx, uid, observedAt, snapshot.tracks, snapshot.removedTracks, snapshot.uploadedTracks); err != nil {
		return err
	}
	if err := writeDashboardCatalog(ctx, tx, snapshot); err != nil {
		return err
	}
	if err := updateLibrarySync(ctx, tx, uid, likesSource, observedAt); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.scheduleIdentityBackfill()
	return nil
}

const insertLikeEvent = `INSERT INTO library_like_events
	(account_uid, track_id, kind, observed_at_ns, occurred_at_ns, previous_sync_at_ns) VALUES (?, ?, ?, ?, ?, ?)`

func writeLikeEvents(ctx context.Context, tx *sql.Tx, snapshot librarySnapshot, previous, observedAt time.Time) error {
	uid := snapshot.accountUID
	active, err := loadActiveLikes(ctx, tx, uid)
	if err != nil {
		return err
	}
	for id := range snapshot.saved {
		oldDate, alreadyLiked := active[id]
		if err := recordLike(ctx, tx, uid, id, alreadyLiked, oldDate, snapshot.likedAt[id], observedAt); err != nil {
			return err
		}
		delete(active, id)
	}
	for id := range active {
		if _, err := tx.ExecContext(ctx, `UPDATE library_likes SET is_liked = 0 WHERE account_uid = ? AND track_id = ?`, uid, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, insertLikeEvent, uid, id, "removed", observedAt.UnixNano(), nil, previous.UnixNano()); err != nil {
			return err
		}
	}
	return nil
}

func recordLike(ctx context.Context, tx *sql.Tx, uid int64, id string, alreadyLiked bool, oldDate, addedAt, observedAt time.Time) error {
	if !alreadyLiked || (!addedAt.IsZero() && !addedAt.Equal(oldDate)) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_likes (account_uid, track_id, is_liked, added_at_ns)
			VALUES (?, ?, 1, ?) ON CONFLICT (account_uid, track_id) DO UPDATE SET is_liked = 1, added_at_ns = excluded.added_at_ns`,
			uid, id, sqliteTime(addedAt)); err != nil {
			return err
		}
	}
	if !alreadyLiked {
		_, err := tx.ExecContext(ctx, insertLikeEvent, uid, id, "added", observedAt.UnixNano(), sqliteTime(addedAt), nil)
		return err
	}
	return nil
}

func writeDashboardCatalog(ctx context.Context, tx *sql.Tx, snapshot librarySnapshot) error {
	catalog, err := dashboardCatalog(ctx, tx, snapshot)
	if err != nil {
		return err
	}
	data, err := json.Marshal(catalog)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO library_catalog (account_uid, data) VALUES (?, ?)
		ON CONFLICT (account_uid) DO UPDATE SET data = excluded.data`, snapshot.accountUID, data)
	return err
}

type listeningRecord struct {
	// The importer supplies a stable key per distinguishable listening, not per track.
	key, trackID string
	playedOn     string // Source's calendar date (YYYY-MM-DD), even when exact time is unknown.
	playedAt     time.Time
	source       string
}

// saveListeningHistory appends a completed import. Repeated or overlapping
// windows leave existing entries intact and never move the sync time back.
func (s *libraryStore) saveListeningHistory(ctx context.Context, uid int64, window listeningWindow, syncedAt time.Time) error {
	if uid <= 0 || syncedAt.IsZero() {
		return errors.New("invalid listening history import")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	insert, err := tx.PrepareContext(ctx, `INSERT INTO listening_history
		(account_uid, entry_key, track_id, played_on, played_at_ns, play_source) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (account_uid, entry_key) DO NOTHING`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, record := range window.records {
		if _, err := time.Parse(time.DateOnly, record.playedOn); err != nil {
			return errors.New("invalid listening date")
		}
		if _, err := insert.ExecContext(ctx, uid, record.key, record.trackID,
			record.playedOn, sqliteTime(record.playedAt), record.source); err != nil {
			return err
		}
	}
	if window.oldestDay != "" {
		if err := updateHistoryCoverage(ctx, tx, uid, window.oldestDay, syncedAt); err != nil {
			return err
		}
	}
	if err := updateLibrarySync(ctx, tx, uid, historySource, syncedAt); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.scheduleIdentityBackfill()
	return nil
}

func updateHistoryCoverage(ctx context.Context, tx *sql.Tx, uid int64, oldestDay string, at time.Time) error {
	if _, err := time.Parse(time.DateOnly, oldestDay); err != nil {
		return errors.New("invalid listening history window")
	}
	var previous int64
	err := tx.QueryRowContext(ctx, `SELECT last_nonempty_at_ns FROM listening_history_coverage WHERE account_uid = ?`, uid).Scan(&previous)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `INSERT INTO listening_history_coverage (account_uid, last_nonempty_at_ns) VALUES (?, ?)`, uid, at.UnixNano())
		return err
	}
	if err != nil || previous >= at.UnixNano() {
		return err
	}
	previousDay := time.Unix(0, previous).In(timelineLocation).Format(time.DateOnly)
	if oldestDay > previousDay {
		// The provider no longer shows the last observed day. This is a
		// possible gap, not evidence there was any activity in it.
		_, err = tx.ExecContext(ctx, `UPDATE listening_history_coverage SET last_nonempty_at_ns = ?,
			gap_after = ?, gap_before = ? WHERE account_uid = ?`, at.UnixNano(), previousDay, oldestDay, uid)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE listening_history_coverage SET last_nonempty_at_ns = ? WHERE account_uid = ?`, at.UnixNano(), uid)
	}
	return err
}

type listeningHistoryStatus struct {
	LastSuccess *time.Time `json:"lastSuccess,omitempty"`
	From        string     `json:"from,omitempty"`
	To          string     `json:"to,omitempty"`
	GapAfter    string     `json:"gapAfter,omitempty"`
	GapBefore   string     `json:"gapBefore,omitempty"`
}

func (s *libraryStore) listeningHistoryStatus(ctx context.Context, uid int64) (listeningHistoryStatus, error) {
	var info listeningHistoryStatus
	var last sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT
		(SELECT last_success_at_ns FROM library_sync WHERE account_uid = ?1 AND source = 'listening_history'),
		COALESCE((SELECT played_on FROM listening_history WHERE account_uid = ?1 ORDER BY played_on LIMIT 1), ''),
		COALESCE((SELECT played_on FROM listening_history WHERE account_uid = ?1 ORDER BY played_on DESC LIMIT 1), ''),
		COALESCE((SELECT gap_after FROM listening_history_coverage WHERE account_uid = ?1), ''),
		COALESCE((SELECT gap_before FROM listening_history_coverage WHERE account_uid = ?1), '')`, uid).
		Scan(&last, &info.From, &info.To, &info.GapAfter, &info.GapBefore)
	if last.Valid {
		at := time.Unix(0, last.Int64).UTC()
		info.LastSuccess = &at
	}
	return info, err
}
