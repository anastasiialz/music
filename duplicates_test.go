package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCollectionFindsVersionsOnlyAmongCurrentLikes(t *testing.T) {
	const path = "/api/collection/tracks"
	store := openTestLibrary(t, t.TempDir())
	now := time.Now()
	if err := store.saveLikes(t.Context(), librarySnapshot{
		accountUID: 42, saved: map[string]bool{"99": true},
		tracks: []track{{ID: "99", Title: "Night Run", Artists: []artist{{Name: "Sample Artist"}}}},
	}, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	tracks := []track{
		{ID: "101", Title: "Night Run", Artists: []artist{{Name: "Sample Artist"}}, Albums: []trackAlbum{{ID: "20", Title: "Original release"}}},
		{ID: "102", Title: " night  run (2024 Remaster)", Artists: []artist{{Name: "SAMPLE ARTIST"}}, Albums: []trackAlbum{{ID: "21", Title: "Reissue"}}},
		{ID: "103", Title: "Night Run - DJ Example Remix", Artists: []artist{{Name: "Sample Artist"}, {Name: "DJ Example"}}},
		{ID: "104", Title: "Night Run [Radio Edit]", Version: "Radio Edit", Artists: []artist{{Name: "Sample Artist"}}},
		{ID: "105", Title: "Night Run", Artists: []artist{{Name: "Another Artist"}}},
		{ID: "106", Title: "Night Run (Part II)", Artists: []artist{{Name: "Sample Artist"}}},
		{ID: "107", Title: "Night Run"},
	}
	snapshot := librarySnapshot{accountUID: 42, saved: make(map[string]bool), tracks: tracks}
	for _, item := range tracks {
		snapshot.saved[string(item.ID)] = true
	}
	const upload = "7173de11-4491-4ede-b5f6-07f2df088bd8"
	snapshot.saved[upload] = true
	snapshot.uploadedTracks = []track{{ID: upload, Title: "Night Run", Source: "UGC", Artists: []artist{{Name: "Sample Artist"}}}}
	if err := store.saveLikes(t.Context(), snapshot, now); err != nil {
		t.Fatal(err)
	}
	a := &app{libraryStore: store, sessions: map[string]*loginSession{
		"owner": {uid: 42, token: "synthetic-token", expiresAt: now.Add(time.Hour)},
		"other": {uid: 1, token: "other-token", expiresAt: now.Add(time.Hour)},
	}, yandex: mockYandex(func(r *http.Request) (*http.Response, error) {
		t.Errorf("duplicates in saved likes should require no request to %s", r.URL.Path)
		return upstreamResult(503, "")
	})}
	call := collectionRequester(t, a)
	call("GET", path, "", 401)
	var body struct {
		Entries []collectionRow
		Groups  []struct {
			Title    string
			TrackIDs []string
		} `json:"duplicateGroups"`
	}
	if err := json.Unmarshal(call("GET", path, "other", 200), &body); err != nil || body.Groups == nil || len(body.Groups) != 0 {
		t.Fatalf("another account should receive an empty list: %+v, %v", body, err)
	}
	if err := json.Unmarshal(call("GET", path, "owner", 200), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Groups) != 1 || body.Groups[0].Title != "Night Run" || len(body.Groups[0].TrackIDs) != 5 {
		t.Fatalf("want one group of five current versions: %+v", body.Groups)
	}
	byID := make(map[string]collectionRow, len(body.Entries))
	for _, item := range body.Entries {
		byID[item.ID] = item
	}
	for i, id := range body.Groups[0].TrackIDs[:4] {
		if id != string(tracks[i].ID) || byID[id].Title == "" {
			t.Fatalf("version %d: %+v", i, byID[id])
		}
	}
	if byID["102"].Album.Name != "Reissue" || byID["103"].Title != "Night Run - DJ Example Remix" {
		t.Fatalf("expected the labels of the individual versions: %+v, %+v", byID["102"], byID["103"])
	}
	if edit, personal := byID["104"], byID[body.Groups[0].TrackIDs[4]]; edit.Version != "Radio Edit" || personal.ID != upload || !personal.Uploaded {
		t.Fatalf("expected the radio edit and personal copy: %+v, %+v", edit, personal)
	}
}

func TestCollectionUploadLocation(t *testing.T) {
	const upload = "7173de11-4491-4ede-b5f6-07f2df088bd8"
	const archived = "78b7ee81-694d-41a6-a8f0-e52d1e92eb4e"
	store := openTestLibrary(t, t.TempDir())
	snapshot := librarySnapshot{
		accountUID: 42, saved: map[string]bool{"101": true, upload: true},
		tracks: []track{{ID: "101", Title: "Night Run", Artists: []artist{{Name: "Sample Artist"}},
			Albums: []trackAlbum{{ID: "20", Title: "Original release"}}}},
		uploadedTracks: []track{{ID: upload, Title: " night   run ", Source: "UGC", Artists: []artist{{Name: "SAMPLE ARTIST"}}}},
	}
	if err := store.saveLikes(t.Context(), librarySnapshot{
		accountUID: 42, saved: map[string]bool{archived: true},
		uploadedTracks: []track{{ID: archived, Title: "Archived upload", Source: "UGC"}},
	}, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := store.saveLikes(t.Context(), snapshot, time.Now()); err != nil {
		t.Fatal(err)
	}
	var playlistsOffline bool
	a := &app{libraryStore: store, sessions: map[string]*loginSession{
		"owner": {uid: 42, token: "synthetic-token", profile: listenerProfile{Login: "test-user"}, expiresAt: time.Now().Add(time.Hour)},
	}, yandex: mockYandex(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "OAuth synthetic-token" {
			t.Error("playlist lookup requires the account token")
		}
		switch r.URL.Path {
		case "/users/42/playlists/list":
			if playlistsOffline {
				return upstreamResult(503, "")
			}
			return upstreamResult(200, `{"result":[{"kind":0},{"kind":3},{"kind":1002,"title":"Another playlist"},{"kind":1001,"title":"Uploads"}]}`)
		case "/users/42/playlists/1001":
			return upstreamResult(200, `{"result":{"kind":1001,"trackCount":4,
				"tracks":[{"id":"`+upload+`","track":{"id":"`+upload+`","title":"Night Run","ugcArtistName":"Sample Artist","trackSource":"UGC"}},
				{"id":103,"track":{"title":"Repeat Me","artists":[{"name":"Sample Artist"}]}},{"id":103},
				{"id":104,"track":{"title":"Incomplete"}}]}}`)
		case "/users/42/playlists/1002":
			return upstreamResult(200, `{"result":{"kind":1002,"title":"Another playlist","trackCount":5,
				"tracks":[{"id":101},{"id":102,"track":{"id":102,"title":"Night Run","artists":[{"name":"Another Artist"}]}},{"id":103},{"id":103},
				{"id":105,"track":{"title":"Incomplete"}}]}}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			return upstreamResult(404, "")
		}
	})}
	call := collectionRequester(t, a)
	r := httptest.NewRequest("GET", "/api/collection/uploads/"+upload, nil)
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "owner"})
	w := httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "https://music.yandex.ru/users/test-user/playlists/1001" {
		t.Fatalf("upload link: HTTP %d, Location %q", w.Code, w.Header().Get("Location"))
	}
	call("GET", "/api/collection/uploads/101", "owner", 404)
	call("GET", "/api/collection/uploads/"+upload, "", 401)
	call("GET", "/api/collection/uploads/"+archived, "owner", 404)
	playlistsOffline = true
	call("GET", "/api/collection/uploads/"+archived, "owner", 502)
	w = httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "https://music.yandex.ru/users/test-user/playlists/3" {
		t.Fatalf("liked upload fallback: HTTP %d, Location %q", w.Code, w.Header().Get("Location"))
	}
}

func TestUserPlaylistsReportPartialData(t *testing.T) {
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/users/42/playlists/list":
			return upstreamResult(200, `{"result":[{"kind":1},{"kind":1002},{"kind":1003}]}`)
		case "/users/42/playlists/1":
			return upstreamResult(200, `{"result":{"title":"Available","trackCount":1,"tracks":[{"id":101}]}}`)
		case "/users/42/playlists/1002":
			return upstreamResult(200, `{"result":{"trackCount":2,"tracks":[{"id":102}]}}`)
		default:
			return upstreamResult(200, `{"result":null}`)
		}
	})
	playlists, complete := y.userPlaylists(t.Context(), 42, "synthetic-token")
	if complete || len(playlists) != 1 || playlists[0].Kind != 1 {
		t.Fatalf("want only the complete playlist with a partial-data flag: %v, %t", playlists, complete)
	}
}

func TestUserPlaylistsTreatNullListAsIncomplete(t *testing.T) {
	y := mockYandex(func(r *http.Request) (*http.Response, error) {
		return upstreamResult(200, `{"result":null}`)
	})
	if playlists, complete := y.userPlaylists(t.Context(), 42, "synthetic-token"); complete || len(playlists) != 0 {
		t.Fatalf("want no confirmed playlists for a null catalog reply: %v, %t", playlists, complete)
	}
}
