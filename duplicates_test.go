package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCollectionDuplicatesAndUploadLocation(t *testing.T) {
	const upload = "7173de11-4491-4ede-b5f6-07f2df088bd8"
	const archived = "78b7ee81-694d-41a6-a8f0-e52d1e92eb4e"
	const path = "/api/collection/duplicates"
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
	call("GET", path, "", 401)
	var body struct {
		PlaylistsComplete bool
		Groups            []struct {
			Title  string
			Tracks []struct {
				ID        string
				Playlists []struct {
					Title string
					URL   string
					Count int
				}
			}
		}
	}
	if err := json.Unmarshal(call("GET", path, "owner", 200), &body); err != nil {
		t.Fatal(err)
	}
	if !body.PlaylistsComplete || len(body.Groups) != 2 || body.Groups[0].Title != "Night Run" ||
		len(body.Groups[0].Tracks) != 2 || len(body.Groups[1].Tracks) != 1 {
		t.Fatalf("want two versions of one song and a repeated playlist track: %+v", body)
	}
	repeated := body.Groups[1].Tracks[0]
	if repeated.ID != "103" || len(repeated.Playlists) != 2 || repeated.Playlists[1].Title != "Uploads" ||
		repeated.Playlists[0].Count != 2 || repeated.Playlists[1].Count != 2 {
		t.Fatalf("wrong playlist counts: %+v", repeated)
	}
	locations := map[string]string{}
	for _, item := range body.Groups[0].Tracks {
		if len(item.Playlists) == 1 {
			locations[item.ID] = item.Playlists[0].URL
		}
	}
	if locations[upload] != "https://music.yandex.ru/users/test-user/playlists/1001" ||
		locations["101"] != "https://music.yandex.ru/users/test-user/playlists/1002" {
		t.Fatalf("wrong playlist destinations: %v", locations)
	}
	r := httptest.NewRequest("GET", "/api/collection/uploads/"+upload, nil)
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "owner"})
	w := httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != locations[upload] {
		t.Fatalf("upload link: HTTP %d, Location %q", w.Code, w.Header().Get("Location"))
	}
	call("GET", "/api/collection/uploads/101", "owner", 404)
	call("GET", "/api/collection/uploads/"+upload, "", 401)
	call("GET", "/api/collection/uploads/"+archived, "owner", 404)
	playlistsOffline = true
	call("GET", "/api/collection/uploads/"+archived, "owner", 502)
	if err := json.Unmarshal(call("GET", path, "owner", 200), &body); err != nil {
		t.Fatal(err)
	}
	if body.PlaylistsComplete || len(body.Groups) != 1 {
		t.Fatalf("want saved duplicates when playlists are offline: %+v", body)
	}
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
