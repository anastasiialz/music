package main

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

const favoritesPlaylistKind = 3

type playlistTrack struct {
	ID    catalogID `json:"id"`
	Track struct {
		track
		UGCArtist string `json:"ugcArtistName"`
	} `json:"track"`
}

func (slot playlistTrack) trackID() catalogID {
	if slot.Track.ID != "" {
		return slot.Track.ID
	}
	return slot.ID
}

func (slot playlistTrack) card() track {
	item := slot.Track.track
	item.ID = slot.trackID()
	item.Artists = uploadArtists(item.Artists, slot.Track.UGCArtist)
	return item
}

type userPlaylist struct {
	Kind       int64           `json:"kind"`
	Title      string          `json:"title"`
	TrackCount *int            `json:"trackCount"`
	Tracks     []playlistTrack `json:"tracks"`
}

func (y yandex) userPlaylists(ctx context.Context, uid int64, token string) ([]userPlaylist, bool) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	path := y.musicURL + "/users/" + strconv.FormatInt(uid, 10) + "/playlists/"
	var list struct{ Result *[]userPlaylist }
	if err := y.request(ctx, path+"list", token, nil, &list); err != nil || list.Result == nil {
		return nil, false
	}
	return y.readPlaylists(ctx, token, path, *list.Result)
}

func (y yandex) readPlaylists(ctx context.Context, token, path string, summaries []userPlaylist) ([]userPlaylist, bool) {
	// Bound the number of concurrent requests and keep the order from Yandex.
	var workers sync.WaitGroup
	jobs := make(chan int, len(summaries))
	for i, summary := range summaries {
		if summary.Kind > 0 && summary.Kind != favoritesPlaylistKind {
			jobs <- i
		}
	}
	close(jobs)
	expected := len(jobs)
	found := make([]*userPlaylist, len(summaries))
	for range min(4, expected) {
		workers.Go(func() {
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				found[i] = y.readPlaylist(ctx, token, path, summaries[i])
			}
		})
	}
	workers.Wait()
	playlists := make([]userPlaylist, 0, expected)
	for _, playlist := range found {
		if playlist != nil {
			playlists = append(playlists, *playlist)
		}
	}
	return playlists, len(playlists) == expected
}

func (y yandex) readPlaylist(ctx context.Context, token, path string, summary userPlaylist) *userPlaylist {
	var reply struct{ Result *userPlaylist }
	if err := y.request(ctx, path+strconv.FormatInt(summary.Kind, 10), token, nil, &reply); err != nil || reply.Result == nil {
		return nil
	}
	playlist := reply.Result
	if playlist.TrackCount != nil && len(playlist.Tracks) != *playlist.TrackCount {
		return nil
	}
	playlist.Kind = summary.Kind
	if playlist.Title == "" {
		playlist.Title = summary.Title
	}
	return playlist
}

func playlistOwner(s *loginSession, uid int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.profile.Login != "" {
		return s.profile.Login
	}
	return strconv.FormatInt(uid, 10)
}

func yandexPlaylistURL(owner string, kind int64) string {
	return "https://music.yandex.ru/users/" + url.PathEscape(owner) + "/playlists/" + strconv.FormatInt(kind, 10)
}

func (a *app) openPersonalUpload(w http.ResponseWriter, r *http.Request) {
	s, uid, token := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	id := r.PathValue("track")
	entries, err := a.libraryStore.collectionRows(r.Context(), uid)
	if err != nil {
		problem(w, http.StatusInternalServerError, "Не удалось прочитать сохранённые треки.")
		return
	}
	entry, ok := personalUpload(entries, id)
	if !ok {
		problem(w, http.StatusNotFound, "Личная загрузка не найдена в коллекции.")
		return
	}
	playlists, complete := a.yandex.userPlaylists(r.Context(), uid, token)
	kind := containingPlaylist(playlists, id)
	if kind == 0 && entry.Liked {
		kind = favoritesPlaylistKind
	}
	if kind != 0 {
		http.Redirect(w, r, yandexPlaylistURL(playlistOwner(s, uid), kind), http.StatusSeeOther)
		return
	}
	if !complete {
		problem(w, http.StatusBadGateway, "Яндекс не вернул все плейлисты. Попробуйте ещё раз.")
		return
	}
	problem(w, http.StatusNotFound, "Трек не найден в ваших плейлистах Яндекс Музыки.")
}

func personalUpload(entries []collectionRow, id string) (collectionRow, bool) {
	for _, entry := range entries {
		if entry.ID == id && entry.Uploaded {
			return entry, true
		}
	}
	return collectionRow{}, false
}

func containingPlaylist(playlists []userPlaylist, id string) int64 {
	for _, playlist := range playlists {
		for _, slot := range playlist.Tracks {
			if string(slot.trackID()) == id {
				return playlist.Kind
			}
		}
	}
	return 0
}
