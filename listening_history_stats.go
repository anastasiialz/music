package main

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
)

const historyTopSize = 10

type historyPeriod struct {
	from, to string // Inclusive source calendar dates.
}

func parseHistoryPeriod(value string) (historyPeriod, error) {
	layout, months := "2006", 12
	if len(value) == len("2006-01") {
		layout, months = "2006-01", 1
	}
	start, err := time.Parse(layout, value)
	if err != nil || start.Year() < 1 || start.Format(layout) != value {
		return historyPeriod{}, errors.New("invalid history period")
	}
	return historyPeriod{
		from: start.Format(time.DateOnly),
		to:   start.AddDate(0, months, -1).Format(time.DateOnly),
	}, nil
}

type historyTrackRank struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Count int    `json:"count"`
	Days  int    `json:"days"`
}

type historyArtistRank struct {
	namedCount
	Tracks int `json:"tracks"`
}

type historyStats struct {
	Records    int                 `json:"records"`
	TrackCount int                 `json:"trackCount"`
	DayCount   int                 `json:"dayCount"`
	From       string              `json:"from,omitempty"`
	To         string              `json:"to,omitempty"`
	GapAfter   string              `json:"gapAfter,omitempty"`
	GapBefore  string              `json:"gapBefore,omitempty"`
	Tracks     []historyTrackRank  `json:"tracks"`
	Artists    []historyArtistRank `json:"artists"`
	Genres     []namedCount        `json:"genres"`
}

func (s *libraryStore) historyStats(ctx context.Context, uid int64, period historyPeriod) (historyStats, error) {
	stats := historyStats{
		Tracks: []historyTrackRank{}, Artists: []historyArtistRank{}, Genres: []namedCount{},
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return stats, err
	}
	defer tx.Rollback()

	var gapAfter, gapBefore string
	err = tx.QueryRowContext(ctx, `SELECT
		COALESCE((SELECT gap_after FROM listening_history_coverage WHERE account_uid = ?1), ''),
		COALESCE((SELECT gap_before FROM listening_history_coverage WHERE account_uid = ?1), '')`, uid).
		Scan(&gapAfter, &gapBefore)
	if err != nil {
		return stats, err
	}
	// Both boundary days belong to observed windows. Only dates strictly
	// between them can be part of the gap.
	if after, err := time.Parse(time.DateOnly, gapAfter); err == nil {
		firstGapDay := after.AddDate(0, 0, 1).Format(time.DateOnly)
		if firstGapDay < gapBefore && firstGapDay <= period.to && gapBefore > period.from {
			stats.GapAfter, stats.GapBefore = gapAfter, gapBefore
		}
	}

	rows, err := tx.QueryContext(ctx, `SELECT track_id, played_on, COUNT(*)
		FROM listening_history WHERE account_uid = ? AND played_on BETWEEN ? AND ?
		GROUP BY track_id, played_on`, uid, period.from, period.to)
	if err != nil {
		return stats, err
	}
	defer rows.Close()
	tracks := make(map[string]historyTrackRank)
	days := make(map[string]struct{})
	for rows.Next() {
		var id, day string
		var count int
		if err := rows.Scan(&id, &day, &count); err != nil {
			return stats, err
		}
		row := tracks[id]
		row.ID = id
		row.Count += count
		row.Days++
		tracks[id] = row
		days[day] = struct{}{}
		stats.Records += count
		if stats.From == "" || day < stats.From {
			stats.From = day
		}
		stats.To = max(stats.To, day)
	}
	if err := rows.Err(); err != nil {
		return stats, err
	}
	if err := tx.Commit(); err != nil {
		return stats, err
	}
	stats.TrackCount, stats.DayCount = len(tracks), len(days)
	for _, row := range tracks {
		stats.Tracks = append(stats.Tracks, row)
	}
	return stats, nil
}

func (stats *historyStats) rank(metadata map[string]track, labels map[string]string) {
	artists := make(map[string]historyArtistRank)
	genres := make(map[string]int)
	for i := range stats.Tracks {
		row := &stats.Tracks[i]
		item := metadata[row.ID]
		row.Title = strings.TrimSpace(item.Title)
		genres[trackGenre(item, labels)] += row.Count
		credited := make(map[string]bool)
		for _, artist := range item.Artists {
			name := strings.TrimSpace(artist.Name)
			key := artist.key(name)
			if name == "" || credited[key] {
				continue
			}
			credited[key] = true
			rank := artists[key]
			if rank.Name == "" || name < rank.Name {
				rank.Name = name
			}
			rank.Count += row.Count
			rank.Tracks++
			artists[key] = rank
		}
	}
	for _, row := range artists {
		stats.Artists = append(stats.Artists, row)
	}
	for genre, count := range genres {
		stats.Genres = append(stats.Genres, namedCount{genre, count})
	}
	sort.Slice(stats.Tracks, func(i, j int) bool {
		a, b := stats.Tracks[i], stats.Tracks[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		return a.ID < b.ID
	})
	sort.Slice(stats.Artists, func(i, j int) bool {
		a, b := stats.Artists[i], stats.Artists[j]
		if a.namedCount == b.namedCount {
			return a.Tracks > b.Tracks
		}
		return countOrder(a.namedCount, b.namedCount)
	})
	sort.Slice(stats.Genres, func(i, j int) bool { return countOrder(stats.Genres[i], stats.Genres[j]) })
	stats.Tracks = stats.Tracks[:min(historyTopSize, len(stats.Tracks))]
	stats.Artists = stats.Artists[:min(artistTopSize, len(stats.Artists))]
}

func (a *app) historyStats(w http.ResponseWriter, r *http.Request) {
	_, uid, _ := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	period, err := parseHistoryPeriod(r.PathValue("period"))
	if err != nil {
		problem(w, http.StatusBadRequest, "Выберите календарный месяц или год.")
		return
	}
	ctx := r.Context()
	stats, err := a.libraryStore.historyStats(ctx, uid, period)
	if err != nil {
		problem(w, http.StatusInternalServerError, "Не удалось прочитать статистику прослушиваний.")
		return
	}
	if stats.TrackCount > 0 {
		ids := make([]string, 0, len(stats.Tracks))
		for _, row := range stats.Tracks {
			ids = append(ids, row.ID)
		}
		sort.Strings(ids)
		metadata := a.historyTrackMetadata(ctx, ids)
		var labels map[string]string
		if len(metadata) > 0 {
			labels = a.historyGenreLabels(ctx)
		}
		stats.rank(metadata, labels)
	}
	respond(w, http.StatusOK, stats)
}
