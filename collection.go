package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
)

type collectionFacts struct {
	Title       string      `json:"title,omitempty"`
	Album       savedArtist `json:"album,omitzero"`
	CoverURL    string      `json:"coverUrl,omitempty"`
	ReleaseYear int         `json:"releaseYear,omitempty"`
}

type collectionCard struct {
	collectionFacts
	Version  string        `json:"version,omitempty"`
	Artists  []savedArtist `json:"artists,omitempty"`
	Uploaded bool          `json:"uploaded,omitempty"`
}

func projectCollectionCard(item track) collectionCard {
	return collectionCard{
		collectionFacts: collectionFacts{
			Title: strings.TrimSpace(item.Title), Album: collectionAlbum(item.Albums),
			CoverURL: item.coverURL(), ReleaseYear: trackReleaseYear(item),
		},
		Version:  strings.TrimSpace(item.Version),
		Artists:  trackArtistCredits(item.Artists),
		Uploaded: item.Source == "UGC",
	}
}

func collectionAlbum(albums []trackAlbum) savedArtist {
	for _, album := range albums {
		if title := strings.TrimSpace(album.Title); title != "" {
			return savedArtist{ID: album.ID, Name: title}
		}
	}
	return savedArtist{}
}

func withSavedField[T comparable](current, saved T, field string, fields *[]string) T {
	var zero T
	if current != zero || saved == zero {
		return current
	}
	*fields = append(*fields, field)
	return saved
}

func (card collectionCard) withSaved(saved collectionCard) (collectionCard, []string) {
	var fields []string
	card.Title = withSavedField(card.Title, saved.Title, "title", &fields)
	if len(card.Artists) == 0 && len(saved.Artists) > 0 {
		card.Artists = saved.Artists
		fields = append(fields, "artists")
	}
	card.Album = withSavedField(card.Album, saved.Album, "album", &fields)
	card.CoverURL = withSavedField(card.CoverURL, saved.CoverURL, "cover", &fields)
	card.ReleaseYear = withSavedField(card.ReleaseYear, saved.ReleaseYear, "year", &fields)
	if card.Version == "" {
		card.Version = saved.Version
	}
	card.Uploaded = card.Uploaded || saved.Uploaded
	return card, fields
}

func trackAvailability(item track) string {
	switch {
	case item.Available == nil:
		return "unknown"
	case *item.Available:
		return "available"
	default:
		return "unavailable"
	}
}

type collectionRow struct {
	collectionCard
	ID                string   `json:"id"`
	Liked             bool     `json:"liked"`
	Availability      string   `json:"availability"`
	AvailabilitySaved bool     `json:"availabilitySaved,omitempty"`
	Missing           []string `json:"missing,omitempty"`
	Saved             []string `json:"saved,omitempty"`
	Changed           bool     `json:"changed,omitempty"`
	AIState           string   `json:"aiState"`
	AILabel           string   `json:"aiLabel,omitempty"`
}

func collectionMissing(current track, card collectionCard) []string {
	if current.ID == "" {
		return []string{"card"}
	}
	var missing []string
	if card.Title == "" {
		missing = append(missing, "title")
	}
	if len(card.Artists) == 0 {
		missing = append(missing, "artists")
	}
	return missing
}

func (a *app) collectionTracks(w http.ResponseWriter, r *http.Request) {
	_, uid, _ := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	entries, err := a.libraryStore.collectionRows(r.Context(), uid)
	if err != nil {
		problem(w, http.StatusInternalServerError, "Не удалось прочитать сохранённые треки.")
		return
	}
	respond(w, http.StatusOK, struct {
		Entries         []collectionRow  `json:"entries"`
		DuplicateGroups []duplicateGroup `json:"duplicateGroups"`
	}{entries, findDuplicates(entries)})
}

func (s *libraryStore) fetchLikes(ctx context.Context, y yandex, token string, uid int64) (librarySnapshot, error) {
	previous, err := loadActiveLikes(ctx, s.db, uid)
	if err != nil {
		return librarySnapshot{}, err
	}
	return y.library(ctx, token, uid, previous)
}

func writeCollectionCards(ctx context.Context, tx *sql.Tx, uid int64, at time.Time, batches ...[]track) error {
	for _, item := range slices.Concat(batches...) {
		if err := writeCollectionCard(ctx, tx, uid, item, at); err != nil {
			return err
		}
	}
	return nil
}

func writeCollectionCard(ctx context.Context, tx *sql.Tx, uid int64, item track, at time.Time) error {
	var before collectionArchive
	var previous, saved string
	err := tx.QueryRowContext(ctx, `SELECT last_card, COALESCE(saved_card, 'null')
		FROM collection_catalog WHERE account_uid = ? AND track_id = ?`, uid, item.ID).Scan(&previous, &saved)
	if err == nil {
		err = before.decode(previous, saved)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	latest, err := json.Marshal(item)
	if err != nil {
		return err
	}
	card := projectCollectionCard(item)
	display, _ := card.withSaved(before.saved)
	data, err := json.Marshal(display)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO collection_catalog
		(account_uid, track_id, observed_at_ns, last_card, saved_card, changed) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (account_uid, track_id) DO UPDATE SET observed_at_ns = excluded.observed_at_ns,
		last_card = excluded.last_card, saved_card = excluded.saved_card, changed = MAX(changed, excluded.changed)`,
		uid, item.ID, at.UnixNano(), string(latest), string(data), before.differs(item, card))
	return err
}

type collectionArchive struct {
	latest track
	saved  collectionCard
	legacy bool
}

func (archive *collectionArchive) decode(latest, saved string) error {
	if err := json.Unmarshal([]byte(latest), &archive.latest); err != nil {
		return err
	}
	if saved == "null" { // A migrated card has no earlier per-field archive.
		archive.saved = projectCollectionCard(archive.latest)
		archive.legacy = true
		return nil
	}
	return json.Unmarshal([]byte(saved), &archive.saved)
}

func (archive collectionArchive) differs(item track, card collectionCard) bool {
	if archive.latest.ID == "" {
		return false
	}
	previous := projectCollectionCard(archive.latest)
	// Older responses could leave an ID-only placeholder in the archive.
	if previous.collectionFacts == (collectionFacts{}) && len(previous.Artists) == 0 && archive.latest.Available == nil {
		return false
	}
	// Before the track list, snapshots did not retain album IDs or availability.
	if archive.legacy {
		previous.Album.ID = ""
		card.Album.ID = ""
	}
	return card.collectionFacts != previous.collectionFacts || !slices.Equal(card.Artists, previous.Artists) ||
		(!archive.legacy && trackAvailability(item) != trackAvailability(archive.latest))
}

func (s *libraryStore) collectionRows(ctx context.Context, uid int64) ([]collectionRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT l.track_id, l.is_liked, COALESCE(c.observed_at_ns = s.last_success_at_ns, 0),
		COALESCE(c.last_card, 'null'), COALESCE(c.saved_card, 'null'), COALESCE(c.changed, 0),
		COALESCE(i.title, ''), COALESCE(i.artists, 'null'), ai.label
		FROM library_likes l
		LEFT JOIN library_sync s ON s.account_uid = l.account_uid AND s.source = 'likes'
		LEFT JOIN collection_catalog c USING (account_uid, track_id)
		LEFT JOIN track_identities i ON i.track_id = l.track_id
		LEFT JOIN collection_credits ai ON ai.track_id = l.track_id
		WHERE l.account_uid = ?
		ORDER BY l.is_liked DESC, l.added_at_ns DESC, l.track_id`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []collectionRow{}
	for rows.Next() {
		entry, err := readCollectionRow(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func readCollectionRow(rows *sql.Rows) (collectionRow, error) {
	var entry collectionRow
	var current bool
	var latest, saved, artists string
	var identity collectionCard
	var label sql.NullString
	err := rows.Scan(&entry.ID, &entry.Liked, &current, &latest, &saved, &entry.Changed, &identity.Title, &artists, &label)
	if err != nil {
		return entry, err
	}
	var archive collectionArchive
	if err := archive.decode(latest, saved); err != nil {
		return entry, err
	}
	if err := json.Unmarshal([]byte(artists), &identity.Artists); err != nil {
		return entry, err
	}
	entry.fillCard(current, archive, identity)
	entry.AIState, entry.AILabel = collectionAIState(label), label.String
	return entry, nil
}

func (entry *collectionRow) fillCard(current bool, archive collectionArchive, identity collectionCard) {
	var latest track
	if current {
		latest = archive.latest
	}
	card := projectCollectionCard(latest)
	entry.Missing = collectionMissing(latest, card)
	saved, _ := archive.saved.withSaved(identity)
	entry.collectionCard, entry.Saved = card.withSaved(saved)
	entry.Availability = trackAvailability(latest)
	if !current && !entry.Liked && trackAvailability(archive.latest) == "unavailable" {
		entry.Availability = "unavailable"
		entry.AvailabilitySaved = true
	}
}
