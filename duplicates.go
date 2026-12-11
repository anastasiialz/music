package main

import (
	"cmp"
	"maps"
	"net/http"
	"slices"
	"strings"
)

type playlistPlacement struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Count int    `json:"count"`
}

type duplicateTrack struct {
	ID          string              `json:"id"`
	Album       savedArtist         `json:"album,omitzero"`
	ReleaseYear int                 `json:"releaseYear,omitempty"`
	Uploaded    bool                `json:"uploaded,omitempty"`
	Library     string              `json:"library,omitempty"`
	Playlists   []playlistPlacement `json:"playlists,omitempty"`
}

type duplicateGroup struct {
	Title   string           `json:"title"`
	Artists []savedArtist    `json:"artists"`
	Tracks  []duplicateTrack `json:"tracks"`
}

type trackLocations struct {
	card      collectionCard
	library   string
	playlists []playlistPlacement
}

func (a *app) collectionDuplicates(w http.ResponseWriter, r *http.Request) {
	s, uid, token := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	entries, err := a.libraryStore.collectionRows(r.Context(), uid)
	if err != nil {
		problem(w, http.StatusInternalServerError, "Не удалось прочитать сохранённые треки.")
		return
	}
	playlists, complete := a.yandex.userPlaylists(r.Context(), uid, token)
	respond(w, http.StatusOK, struct {
		Groups   []duplicateGroup `json:"groups"`
		Complete bool             `json:"playlistsComplete"`
	}{findDuplicates(entries, playlists, playlistOwner(s, uid)), complete})
}

func findDuplicates(entries []collectionRow, playlists []userPlaylist, owner string) []duplicateGroup {
	tracks := make(map[string]trackLocations, len(entries))
	for _, entry := range entries {
		name := "archive"
		if entry.Liked {
			name = "liked"
		}
		tracks[entry.ID] = trackLocations{card: entry.collectionCard, library: name}
	}
	for _, playlist := range playlists {
		addPlaylistLocations(tracks, playlist, owner)
	}
	return duplicateGroups(tracks)
}

func addPlaylistLocations(tracks map[string]trackLocations, playlist userPlaylist, owner string) {
	location := playlistPlacement{Title: playlist.Title, URL: yandexPlaylistURL(owner, playlist.Kind), Count: 1}
	for _, slot := range playlist.Tracks {
		item := slot.card()
		id := string(item.ID)
		if id == "" {
			continue
		}
		entry := tracks[id]
		entry.card, _ = entry.card.withSaved(projectCollectionCard(item))
		if last := len(entry.playlists) - 1; last >= 0 && entry.playlists[last].URL == location.URL {
			entry.playlists[last].Count++
		} else {
			entry.playlists = append(entry.playlists, location)
		}
		tracks[id] = entry
	}
}

type duplicateKey struct{ title, artists string }

func duplicateIdentity(card collectionCard) duplicateKey {
	names := make([]string, 0, len(card.Artists))
	for _, artist := range card.Artists {
		if name := normalizeDuplicateText(artist.Name); name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return duplicateKey{normalizeDuplicateText(card.Title), strings.Join(slices.Compact(names), "\x00")}
}

func normalizeDuplicateText(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func duplicateGroups(tracks map[string]trackLocations) []duplicateGroup {
	groups := make(map[duplicateKey]duplicateGroup)
	for _, id := range slices.Sorted(maps.Keys(tracks)) {
		entry := tracks[id]
		key := duplicateIdentity(entry.card)
		if key.title == "" || key.artists == "" {
			continue
		}
		group := groups[key]
		if len(group.Tracks) == 0 {
			group.Title, group.Artists = entry.card.Title, entry.card.Artists
		}
		group.Tracks = append(group.Tracks, duplicateTrack{
			ID: id, Album: entry.card.Album, ReleaseYear: entry.card.ReleaseYear,
			Uploaded: entry.card.Uploaded, Library: entry.library, Playlists: entry.playlists,
		})
		groups[key] = group
	}
	duplicates := []duplicateGroup{}
	keys := slices.SortedFunc(maps.Keys(groups), func(a, b duplicateKey) int {
		return cmp.Or(cmp.Compare(a.title, b.title), cmp.Compare(a.artists, b.artists))
	})
	for _, key := range keys {
		group := groups[key]
		if repeatedTrack(group.Tracks) {
			duplicates = append(duplicates, group)
		}
	}
	return duplicates
}

func repeatedTrack(versions []duplicateTrack) bool {
	if len(versions) > 1 {
		return true
	}
	placements := 0
	for _, placement := range versions[0].Playlists {
		placements += placement.Count
	}
	return placements > 1
}
