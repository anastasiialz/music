package main

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const historyPageSize = 50

type historyCursor struct {
	day   string
	rowID int64
}

func parseHistoryCursor(raw string) (historyCursor, error) {
	if raw == "" {
		return historyCursor{}, nil
	}
	day, row, _ := strings.Cut(raw, ":")
	id, err := strconv.ParseInt(row, 10, 64)
	if _, dateErr := time.Parse(time.DateOnly, day); dateErr != nil || err != nil || id <= 0 {
		return historyCursor{}, errors.New("invalid history cursor")
	}
	return historyCursor{day, id}, nil
}

type historyEntry struct {
	ID      string   `json:"id"`
	Day     string   `json:"day"`
	Source  string   `json:"source,omitempty"`
	Title   string   `json:"title,omitempty"`
	Artists []string `json:"artists,omitempty"`
}

type historyPage struct {
	Entries    []historyEntry `json:"entries"`
	NextCursor string         `json:"nextCursor,omitempty"`
}

func (s *libraryStore) historyPage(ctx context.Context, uid int64, before historyCursor) (historyPage, error) {
	page := historyPage{Entries: []historyEntry{}}
	query := `SELECT track_id, played_on, play_source, rowid FROM listening_history WHERE account_uid = ?`
	args := []any{uid}
	if before.day != "" {
		query += ` AND (played_on, rowid) < (?, ?)`
		args = append(args, before.day, before.rowID)
	}
	// The date is all Yandex gives us. Use rowid only as a pagination
	// tie-breaker within a day, not as a playback order.
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY played_on DESC, rowid DESC LIMIT ?`,
		append(args, historyPageSize+1)...)
	if err != nil {
		return historyPage{}, err
	}
	defer rows.Close()
	var lastID int64
	for rows.Next() {
		if len(page.Entries) == historyPageSize {
			page.NextCursor = page.Entries[len(page.Entries)-1].Day + ":" + strconv.FormatInt(lastID, 10)
			break
		}
		var entry historyEntry
		if err := rows.Scan(&entry.ID, &entry.Day, &entry.Source, &lastID); err != nil {
			return historyPage{}, err
		}
		page.Entries = append(page.Entries, entry)
	}
	return page, rows.Err()
}

func (a *app) historyPage(w http.ResponseWriter, r *http.Request) {
	_, uid, _ := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	before, err := parseHistoryCursor(r.URL.Query().Get("before"))
	if err != nil {
		problem(w, http.StatusBadRequest, "Не удалось открыть эту страницу истории.")
		return
	}
	page, err := a.libraryStore.historyPage(r.Context(), uid, before)
	if err != nil {
		problem(w, http.StatusInternalServerError, "Не удалось прочитать историю прослушиваний.")
		return
	}
	a.enrichHistoryPage(r.Context(), page.Entries)
	respond(w, http.StatusOK, page)
}

func (a *app) enrichHistoryPage(ctx context.Context, entries []historyEntry) {
	var ids []string
	seen := make(map[string]bool)
	for _, entry := range entries {
		if !seen[entry.ID] {
			ids = append(ids, entry.ID)
			seen[entry.ID] = true
		}
	}
	if len(ids) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// A missing track or unavailable catalog must not hide a saved listening.
	tracks, err := a.yandex.trackMetadata(ctx, ids)
	if err != nil {
		return
	}
	metadata := make(map[string]track, len(tracks))
	for _, t := range tracks {
		metadata[string(t.ID)] = t
	}
	for i := range entries {
		entry := &entries[i]
		t := metadata[entry.ID]
		entry.Title = strings.TrimSpace(t.Title)
		for _, artist := range t.Artists {
			if name := strings.TrimSpace(artist.Name); name != "" && !slices.Contains(entry.Artists, name) {
				entry.Artists = append(entry.Artists, name)
			}
		}
	}
}
