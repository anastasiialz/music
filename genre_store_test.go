package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGenreCacheResumesWithoutRepeatingCheckedTracks(t *testing.T) {
	root := t.TempDir()
	tracks := []track{
		{ID: "1", Title: "Known", Artists: []artist{{Name: "Artist"}}},
		{ID: "2", Title: "No genre", Artists: []artist{{Name: "Artist"}}},
		{ID: "3", Title: "Remaining", Artists: []artist{{Name: "Artist"}}},
	}
	library := librarySnapshot{
		accountUID: 42,
		tracks:     tracks,
		saved:      map[string]bool{"1": true, "2": true, "3": true},
		stats:      libraryStats{Tracks: 3},
	}

	ctx, cancel := context.WithCancel(context.Background())
	var firstSearches int
	first := &musicBrainzClient{
		musicBrainzURL: "https://musicbrainz.test",
		http: &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			switch r.URL.Path {
			case "/recording":
				firstSearches++
				query := r.URL.Query().Get("query")
				switch {
				case strings.Contains(query, `"Known"`):
					io.WriteString(w, `{"recordings":[{"id":"known","title":"Known","artist-credit":[{"name":"Artist"}]}]}`)
				case strings.Contains(query, `"No genre"`):
					io.WriteString(w, `{"recordings":[]}`)
				default:
					cancel()
					return nil, context.Canceled
				}
			case "/recording/known":
				io.WriteString(w, `{"genres":[{"name":"grunge","count":3}]}`)
			default:
				t.Fatalf("unexpected provider path %s", r.URL.Path)
			}
			return w.Result(), nil
		})},
	}
	job := &genreJob{cancel: cancel, counts: make(map[string]int), progress: genreProgress{Total: 3}}
	first.analyze(ctx, library, job, root)
	if progress := job.result(); progress.Checked != 2 || progress.Classified != 1 || firstSearches != 3 {
		t.Fatalf("unexpected partial report: %+v (search requests %d)", progress, firstSearches)
	}

	ctx, cancel = context.WithCancel(context.Background())
	var restartedSearches int
	restarted := &musicBrainzClient{
		musicBrainzURL: "https://musicbrainz.test",
		http: &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			if r.URL.Path == "/recording" {
				restartedSearches++
				if !strings.Contains(r.URL.Query().Get("query"), `"Remaining"`) {
					t.Fatal("a previously checked track was queried again")
				}
				io.WriteString(w, `{"recordings":[{"id":"remaining","title":"Remaining","artist-credit":[{"name":"Artist"}]}]}`)
			} else if r.URL.Path == "/recording/remaining" {
				io.WriteString(w, `{"genres":[{"name":"house","count":2}]}`)
			} else {
				t.Fatalf("unexpected provider path %s", r.URL.Path)
			}
			return w.Result(), nil
		})},
	}
	job = &genreJob{cancel: cancel, counts: make(map[string]int), progress: genreProgress{Total: 3}}
	restarted.analyze(ctx, library, job, root)
	if p := job.result(); !p.Done || p.Cached != 2 || p.Checked != 3 || p.Classified != 2 ||
		p.Failed != 0 || restartedSearches != 1 {
		t.Fatalf("unexpected resumed report: %+v (search requests %d)", p, restartedSearches)
	}

	otherAccount, err := openGenreStore(root, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := otherAccount.lookup(genreCacheKey(tracks[0])); found || err != nil {
		t.Fatalf("cache entry visible to another account: found=%v, err=%v", found, err)
	}
}
