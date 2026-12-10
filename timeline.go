package main

import (
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"
)

const monthFormat = "2006-01"

var timelineLocation = func() *time.Location {
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		panic(err)
	}
	return loc
}()

type monthLikes struct {
	Month string `json:"month"`
	Count int    `json:"count"`
}

type timelineOverview struct {
	libraryStats
	Months      []monthLikes `json:"months"`
	Undated     int          `json:"undated"`
	Years       []yearLikes  `json:"years"`
	GenreTrends []genreTrend `json:"genreTrends"`
}

func (s librarySnapshot) overview() timelineOverview {
	result := timelineOverview{libraryStats: s.stats, Months: []monthLikes{}, Years: []yearLikes{}, GenreTrends: []genreTrend{}}
	counts := make(map[string]int)
	savedByYear := make(map[int]map[string]bool)
	for id := range s.saved {
		added, ok := s.likedAt[id]
		if !ok {
			result.Undated++
			continue
		}
		local := added.In(timelineLocation)
		counts[local.Format(monthFormat)]++
		year := local.Year()
		if savedByYear[year] == nil {
			savedByYear[year] = make(map[string]bool)
		}
		savedByYear[year][id] = true
	}
	if len(counts) == 0 {
		return result
	}

	months := make([]string, 0, len(counts))
	for month := range counts {
		months = append(months, month)
	}
	sort.Strings(months)
	first, _ := time.ParseInLocation(monthFormat, months[0], timelineLocation)
	last, _ := time.ParseInLocation(monthFormat, months[len(months)-1], timelineLocation)
	for month := first; !month.After(last); month = month.AddDate(0, 1, 0) {
		key := month.Format(monthFormat)
		result.Months = append(result.Months, monthLikes{key, counts[key]})
	}
	result.Years = s.yearlyLikes(first.Year(), last.Year(), savedByYear)
	result.GenreTrends = genreTrends(result.Years)
	return result
}

type likedTrack struct {
	ID      string    `json:"id"`
	Title   string    `json:"title,omitempty"`
	Artists []string  `json:"artists,omitempty"`
	AddedAt time.Time `json:"addedAt"`
}

type monthReport struct {
	libraryStats
	Entries []likedTrack `json:"entries"`
}

func (s librarySnapshot) reportForMonth(start time.Time) monthReport {
	end := start.AddDate(0, 1, 0)
	saved := make(map[string]bool)
	for id := range s.saved {
		added, ok := s.likedAt[id]
		if ok && !added.Before(start) && added.Before(end) {
			saved[id] = true
		}
	}

	metadata := make(map[string]track, len(saved))
	for _, entry := range s.tracks {
		id := string(entry.ID)
		if _, exists := metadata[id]; saved[id] && !exists {
			metadata[id] = entry
		}
	}
	entries := make([]likedTrack, 0, len(saved))
	for id := range saved {
		t := metadata[id]
		row := likedTrack{ID: id, Title: strings.TrimSpace(t.Title), AddedAt: s.likedAt[id]}
		for _, a := range t.Artists {
			if name := strings.TrimSpace(a.Name); name != "" && !slices.Contains(row.Artists, name) {
				row.Artists = append(row.Artists, name)
			}
		}
		entries = append(entries, row)
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.AddedAt.Equal(b.AddedAt) {
			return a.ID < b.ID
		}
		return a.AddedAt.After(b.AddedAt)
	})
	return monthReport{libraryStats: summarize(s.tracks, saved, s.genreLabels), Entries: entries}
}

func (a *app) monthStats(w http.ResponseWriter, r *http.Request) {
	s := a.session(r)
	if s == nil {
		problem(w, 401, "Войдите через Яндекс, чтобы посмотреть коллекцию.")
		return
	}
	s.mu.Lock()
	active := s.token != "" && time.Now().Before(s.expiresAt)
	library := s.library
	s.mu.Unlock()
	if !active {
		problem(w, 401, "Войдите через Яндекс, чтобы посмотреть коллекцию.")
		return
	}
	if library == nil {
		problem(w, 409, "Сначала загрузите коллекцию из Яндекс Музыки.")
		return
	}
	month := r.PathValue("month")
	start, err := time.ParseInLocation(monthFormat, month, timelineLocation)
	if err != nil || start.Format(monthFormat) != month {
		problem(w, 400, "Не удалось распознать выбранный месяц.")
		return
	}
	respond(w, 200, library.reportForMonth(start))
}
