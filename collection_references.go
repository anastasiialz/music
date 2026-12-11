package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var publicCollectionTrackID = regexp.MustCompile(`^[1-9][0-9]*$`)

type referenceSource struct {
	Name       string   `json:"name"`
	URL        string   `json:"url"`
	Language   string   `json:"language,omitempty"`
	Text       string   `json:"text,omitempty"`
	History    string   `json:"history,omitempty"`
	HistoryURL string   `json:"historyUrl,omitempty"`
	LicenseURL string   `json:"licenseUrl,omitempty"`
	Facts      []string `json:"facts,omitempty"`
}

type referenceEntry struct {
	Kind    string            `json:"kind"`
	Name    string            `json:"name"`
	Sources []referenceSource `json:"sources"`
}

type trackReference struct {
	Entries     []referenceEntry `json:"entries,omitempty"`
	Unavailable bool             `json:"unavailable,omitempty"`
}

type referenceInput struct {
	Title    string
	ISRC     string
	Version  string
	Duration int
	Artists  []string
	Album    string
	Year     int
}

func (s *libraryStore) referenceInput(ctx context.Context, uid int64, id string) (referenceInput, error) {
	var latest, saved string
	err := s.db.QueryRowContext(ctx, `SELECT last_card, COALESCE(saved_card, 'null')
		FROM collection_catalog WHERE account_uid = ? AND track_id = ?`, uid, id).Scan(&latest, &saved)
	if err != nil {
		return referenceInput{}, err
	}
	var archive collectionArchive
	if err := archive.decode(latest, saved); err != nil {
		return referenceInput{}, err
	}
	card, _ := projectCollectionCard(archive.latest).withSaved(archive.saved)
	if card.Uploaded || card.Title == "" || len(card.Artists) == 0 {
		return referenceInput{}, sql.ErrNoRows
	}
	input := referenceInput{Title: card.Title, ISRC: archive.latest.ISRC, Version: card.Version,
		Duration: archive.latest.DurationMS, Album: card.Album.Name}
	for _, artist := range card.Artists {
		input.Artists = append(input.Artists, artist.Name)
	}
	for _, album := range archive.latest.Albums {
		if strings.TrimSpace(album.Title) == input.Album {
			input.Year = trackReleaseYear(track{Albums: []trackAlbum{album}})
			break
		}
	}
	return input, nil
}

func (s *libraryStore) loadReference(ctx context.Context, uid int64, id, key string) (trackReference, time.Time, error) {
	var raw string
	var checked int64
	err := s.db.QueryRowContext(ctx, `SELECT data, checked_at_ns FROM collection_references
		WHERE account_uid = ? AND track_id = ? AND identity = ?`, uid, id, key).Scan(&raw, &checked)
	if errors.Is(err, sql.ErrNoRows) {
		return trackReference{}, time.Time{}, nil
	}
	var data trackReference
	if err == nil {
		err = json.Unmarshal([]byte(raw), &data)
	}
	return data, time.Unix(0, checked), err
}

func (s *libraryStore) saveReference(ctx context.Context, uid int64, id, key string, data trackReference, checked time.Time) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO collection_references (account_uid, track_id, identity, data, checked_at_ns)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (account_uid, track_id) DO UPDATE SET identity = excluded.identity,
		data = excluded.data, checked_at_ns = excluded.checked_at_ns
		WHERE collection_references.checked_at_ns <= excluded.checked_at_ns`, uid, id, key, string(raw), checked.UnixNano())
	return err
}

func (a *app) loadTrackReference(ctx context.Context, uid int64, id string, input referenceInput) (trackReference, error) {
	identity, err := json.Marshal(input)
	if err != nil {
		return trackReference{}, err
	}
	key := fmt.Sprintf("%x", sha256.Sum256(identity))
	data, checked, err := a.libraryStore.loadReference(ctx, uid, id, key)
	if err != nil {
		return trackReference{}, err
	}
	now := time.Now()
	ttl := 90 * 24 * time.Hour
	expected := 1 + len(input.Artists)
	if input.Album != "" {
		expected++
	}
	if len(data.Entries) < expected {
		ttl = 7 * 24 * time.Hour
	}
	if now.Before(checked.Add(ttl)) {
		return data, nil
	}
	lookup, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	result, err := a.musicBrainz.trackReference(lookup, input)
	if err != nil {
		if len(data.Entries) > 0 {
			result = data
		}
		result.Unavailable = true
		return result, nil
	}
	return result, a.libraryStore.saveReference(ctx, uid, id, key, result, now)
}

func (a *app) collectionTrackReference(w http.ResponseWriter, r *http.Request) {
	_, uid, _ := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	id := r.PathValue("track")
	if !publicCollectionTrackID.MatchString(id) {
		problem(w, http.StatusNotFound, "Справка для этого трека недоступна.")
		return
	}
	data, err := a.referenceForTrack(r.Context(), uid, id)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, http.StatusNotFound, "Справка для этого трека недоступна.")
		return
	}
	if err != nil {
		log.Printf("Read collection reference: %v", err)
		problem(w, http.StatusInternalServerError, "Не удалось открыть справку.")
		return
	}
	respond(w, http.StatusOK, data)
}

func (a *app) referenceForTrack(ctx context.Context, uid int64, id string) (trackReference, error) {
	input, err := a.libraryStore.referenceInput(ctx, uid, id)
	if err != nil {
		return trackReference{}, err
	}
	if a.musicBrainz == nil {
		return trackReference{Unavailable: true}, nil
	}
	return a.loadTrackReference(ctx, uid, id, input)
}
