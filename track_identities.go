package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"slices"
	"strings"
	"time"
)

// Keep only credits needed to identify and look up a track.
type savedArtist struct {
	ID   catalogID `json:"id,omitempty"`
	Name string    `json:"name"`
}

func trackArtistCredits(artists []artist) []savedArtist {
	credits := make([]savedArtist, 0, len(artists))
	seen := make(map[string]bool)
	for _, item := range artists {
		name := strings.TrimSpace(item.Name)
		key := item.key(name)
		if name != "" && !seen[key] {
			credits = append(credits, savedArtist{ID: item.ID, Name: name})
			seen[key] = true
		}
	}
	return credits
}

func (t track) withSavedIdentity(saved track) track {
	if t.ID == "" {
		return saved
	}
	if strings.TrimSpace(t.Title) == "" {
		t.Title = saved.Title
	}
	if len(saved.Artists) != 0 && !slices.ContainsFunc(t.Artists, func(a artist) bool {
		return strings.TrimSpace(a.Name) != ""
	}) {
		t.Artists = saved.Artists
	}
	return t
}

func readTrackIdentities(ctx context.Context, db libraryReader, query string, args ...any) (map[string]track, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tracks := make(map[string]track)
	for rows.Next() {
		var item track
		var artists string
		if err := rows.Scan(&item.ID, &item.Title, &artists); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(artists), &item.Artists); err != nil {
			return nil, err
		}
		tracks[string(item.ID)] = item
	}
	return tracks, rows.Err()
}

func (s *libraryStore) trackIdentities(ctx context.Context, ids []string) (map[string]track, error) {
	data, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	return readTrackIdentities(ctx, s.db, `SELECT track_id, title, artists FROM track_identities
		WHERE track_id IN (SELECT value FROM json_each(?))`, string(data))
}

func writeTrackIdentities(ctx context.Context, tx *sql.Tx, tracks []track, observedAt time.Time) error {
	if len(tracks) == 0 {
		return nil
	}
	upsert, err := tx.PrepareContext(ctx, `INSERT INTO track_identities
		(track_id, title, artists, title_at_ns, artists_at_ns) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(track_id) DO UPDATE SET
		title = CASE WHEN excluded.title_at_ns > track_identities.title_at_ns
			THEN excluded.title ELSE track_identities.title END,
		artists = CASE WHEN excluded.artists_at_ns > track_identities.artists_at_ns
			THEN excluded.artists ELSE track_identities.artists END,
		title_at_ns = MAX(excluded.title_at_ns, track_identities.title_at_ns),
		artists_at_ns = MAX(excluded.artists_at_ns, track_identities.artists_at_ns)
		WHERE excluded.title_at_ns > track_identities.title_at_ns
		   OR excluded.artists_at_ns > track_identities.artists_at_ns`)
	if err != nil {
		return err
	}
	defer upsert.Close()
	at := observedAt.UnixNano()
	for _, item := range tracks {
		if item.ID == "" {
			continue
		}
		title := strings.TrimSpace(item.Title)
		var titleAt, artistsAt int64
		if title != "" {
			titleAt = at
		}
		credits := trackArtistCredits(item.Artists)
		if len(credits) != 0 {
			artistsAt = at
		}
		if titleAt == 0 && artistsAt == 0 {
			continue
		}
		artists, err := json.Marshal(credits)
		if err != nil {
			return err
		}
		if _, err := upsert.ExecContext(ctx, item.ID, title, string(artists), titleAt, artistsAt); err != nil {
			return err
		}
	}
	return nil
}

func (s *libraryStore) saveTrackIdentities(ctx context.Context, tracks []track, observedAt time.Time) error {
	if len(tracks) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeTrackIdentities(ctx, tx, tracks, observedAt); err != nil {
		return err
	}
	return tx.Commit()
}

// Keep identities from existing snapshots before a newer likes sync replaces them.
func seedTrackIdentities(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT c.data, COALESCE(s.last_success_at_ns, 1)
		FROM library_catalog c LEFT JOIN library_sync s ON s.account_uid = c.account_uid AND s.source = 'likes'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type snapshot struct {
		catalog libraryCatalog
		at      int64
	}
	var snapshots []snapshot
	for rows.Next() {
		var row snapshot
		var data []byte
		if err := rows.Scan(&data, &row.at); err != nil {
			return err
		}
		if err := json.Unmarshal(data, &row.catalog); err != nil {
			return err
		}
		snapshots = append(snapshots, row)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, row := range snapshots {
		if err := writeTrackIdentities(ctx, tx, row.catalog.Tracks, time.Unix(0, row.at)); err != nil {
			return err
		}
	}
	return nil
}

func (s *libraryStore) scheduleIdentityBackfill() {
	select {
	case s.identityBackfill <- struct{}{}:
	default:
	}
}

func (s *libraryStore) runIdentityBackfill(ctx context.Context, y yandex) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := s.backfillTrackIdentities(ctx, y); err != nil && ctx.Err() == nil {
			log.Printf("Cannot backfill track identities: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.identityBackfill:
		}
	}
}

func (s *libraryStore) backfillTrackIdentities(ctx context.Context, y yandex) error {
	rows, err := s.db.QueryContext(ctx, `SELECT stored.track_id
		FROM (SELECT track_id FROM listening_history UNION SELECT track_id FROM library_likes) stored
		LEFT JOIN track_identities i ON i.track_id = stored.track_id
		WHERE i.track_id IS NULL OR i.title_at_ns = 0 OR i.artists_at_ns = 0
		ORDER BY stored.track_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for batch := range slices.Chunk(ids, catalogTrackBatchSize) {
		at := time.Now()
		tracks, err := y.trackMetadata(ctx, batch)
		if err != nil {
			return err
		}
		tracks = slices.DeleteFunc(tracks, func(t track) bool { return !slices.Contains(batch, string(t.ID)) })
		if err := s.saveTrackIdentities(ctx, tracks, at); err != nil {
			return err
		}
	}
	return nil
}
