package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMusicBrainzGenreReport(t *testing.T) {
	upstream := testTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" {
			t.Error("external genre source received authentication header")
		}
		w := httptest.NewRecorder()
		q := r.URL.Query()
		var response string
		switch r.URL.Path {
		case "/recording":
			if !strings.Contains(q.Get("query"), `artist:"Артист"`) || !strings.Contains(q.Get("query"), `release:"Альбом"`) {
				t.Error("recording search missing the artist or album")
			}
			response = `{"recordings":[
				{"id":"unrelated","title":"Песня","length":200000,"artist-credit":[{"name":"Другой"}]},
				{"id":"live","title":"Песня","length":200000,"artist-credit":[{"name":"Артист"}],"releases":[{"title":"Концерт"}]},
				{"id":"recording-1","title":"Песня","length":201000,"artist-credit":[{"name":"Артист"}],"releases":[{"title":"Альбом"}]}
			]}`
		case "/recording/recording-1":
			response = `{"genres":[],"releases":[{"id":"release-1","title":"Альбом","release-group":{"id":"group-1","title":"Альбом"}}]}`
		case "/release-group/group-1":
			response = `{"genres":[{"name":"rock","count":1},{"name":"post-punk","count":4}]}`
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = io.WriteString(w, response)
		return w.Result(), nil
	})

	var entry track
	if err := json.Unmarshal([]byte(`{"id":"1","title":"Песня","durationMs":200000,"genre":"pop","albums":[{"title":"Альбом","genre":"rock"}],"artists":[{"name":"Артист"}]}`), &entry); err != nil {
		t.Fatal(err)
	}
	if got := trackGenre(entry, nil); got != "Поп" {
		t.Fatalf("Yandex must prefer track genre, got %q", got)
	}
	saved := map[string]bool{"1": true, "2": true}
	library := openTestLibrary(t, t.TempDir())
	if err := library.saveLikes(t.Context(), librarySnapshot{accountUID: 42, tracks: []track{entry}, saved: saved}, time.Now()); err != nil {
		t.Fatal(err)
	}
	app := &app{
		genreDataDir: t.TempDir(),
		musicBrainz:  &musicBrainzClient{http: &http.Client{Transport: upstream}, musicBrainzURL: "https://musicbrainz.test"},
		libraryStore: library,
		sessions:     map[string]*loginSession{"session": {token: "yandex-token", expiresAt: time.Now().Add(time.Minute), uid: 42}},
	}
	handler := app.handler()
	call := func(method string, authenticated bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/genres/musicbrainz", nil)
		if authenticated {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: "session"})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := call("POST", false); w.Code != 401 {
		t.Fatalf("unauthenticated job returned %d", w.Code)
	}
	w := call("POST", true)
	if w.Code != 200 {
		t.Fatalf("MusicBrainz job returned %d", w.Code)
	}
	deadline := time.Now().Add(time.Second)
	for {
		w = call("GET", true)
		var progress genreProgress
		if err := json.Unmarshal(w.Body.Bytes(), &progress); err != nil || w.Code != 200 {
			t.Fatalf("bad MusicBrainz status: %s", w.Body)
		}
		if progress.Done {
			if progress.Total != 2 || progress.Checked != 2 || progress.Classified != 1 || progress.Failed != 0 ||
				progress.GenreCount != 1 || len(progress.Genres) != 2 ||
				progress.Genres[0] != (namedCount{"post-punk", 1}) || progress.Genres[1] != (namedCount{unknownGenre, 1}) {
				t.Fatalf("unexpected MusicBrainz result: %+v", progress)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("job did not complete")
		}
		time.Sleep(time.Millisecond)
	}
}
