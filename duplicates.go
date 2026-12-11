package main

import (
	"cmp"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

type duplicateTrack struct {
	ID          string      `json:"id"`
	Title       string      `json:"title"`
	Version     string      `json:"version,omitempty"`
	Album       savedArtist `json:"album,omitzero"`
	ReleaseYear int         `json:"releaseYear,omitempty"`
	Uploaded    bool        `json:"uploaded,omitempty"`
}

type duplicateGroup struct {
	Title  string           `json:"title"`
	Artist string           `json:"artist"`
	Tracks []duplicateTrack `json:"tracks"`
}

func (a *app) collectionDuplicates(w http.ResponseWriter, r *http.Request) {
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
		Groups []duplicateGroup `json:"groups"`
	}{findDuplicates(entries)})
}

type duplicateKey struct{ title, artist string }

func findDuplicates(entries []collectionRow) []duplicateGroup {
	groups := make(map[duplicateKey]duplicateGroup)
	for _, entry := range entries {
		if !entry.Liked || entry.Title == "" || len(entry.Artists) == 0 {
			continue
		}
		title := duplicateBaseTitle(entry.Title)
		// Remixes can add a guest or remixer to the original lead credit.
		artist := entry.Artists[0].Name
		key := duplicateKey{normalizeDuplicateText(title), normalizeDuplicateText(artist)}
		group := groups[key]
		group.Title, group.Artist = title, artist
		group.Tracks = append(group.Tracks, duplicateTrack{
			ID: entry.ID, Title: entry.Title, Version: entry.Version, Album: entry.Album,
			ReleaseYear: entry.ReleaseYear, Uploaded: entry.Uploaded,
		})
		groups[key] = group
	}
	return sortedDuplicates(groups)
}

func sortedDuplicates(groups map[duplicateKey]duplicateGroup) []duplicateGroup {
	keys := slices.SortedFunc(maps.Keys(groups), func(a, b duplicateKey) int {
		return cmp.Or(cmp.Compare(a.title, b.title), cmp.Compare(a.artist, b.artist))
	})
	duplicates := []duplicateGroup{}
	for _, key := range keys {
		group := groups[key]
		if len(group.Tracks) > 1 {
			duplicates = append(duplicates, group)
		}
	}
	return duplicates
}

func normalizeDuplicateText(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

var (
	versionSuffix = regexp.MustCompile(`^(.+)(?:\(([^()]*)\)|\[([^\[\]]*)\]| [-–—] ([^()\[\]]+))$`)
	versionMarker = regexp.MustCompile(`(?i)(^|[^\pL\pN])(remix(?:ed)?|remaster(?:ed)?|re-?recorded|reissue|ремикс|ремастер(?:инг)?)([^\pL\pN]|$)`)
	versionEnding = regexp.MustCompile(`(?i)(^|[^\pL\pN])(edit|mix|version|acoustic|instrumental|demo|stereo|mono|live|версия|эдит|микс|акустика|демо)( [0-9]{4})?$`)
)

// Only strip a recognized version label at the end of the title. A subtitle
// such as "(Part II)" is part of the song title.
func duplicateBaseTitle(title string) string {
	title = strings.Join(strings.Fields(title), " ")
	for {
		parts := versionSuffix.FindStringSubmatch(title)
		if parts == nil {
			return title
		}
		label := strings.TrimSpace(cmp.Or(parts[2], parts[3], parts[4]))
		if !versionMarker.MatchString(label) && !versionEnding.MatchString(label) {
			return title
		}
		title = strings.TrimSpace(parts[1])
	}
}
