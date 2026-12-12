package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	fixtureRecording = "85f0ac5d-4a03-4fe7-a2f2-21339fe85dec"
	fixtureArtist    = "c9620f88-343b-4a58-8d3e-073955a2ea0d"
	fixtureAlbum     = "fc5e74eb-0fdb-467e-8dfe-94f1c9f786b8"
)

func TestTrackReferenceSurvivesAlbumTypoWithOneSearch(t *testing.T) {
	root := t.TempDir()
	store := openTestLibrary(t, root)
	now := time.Now()
	item := track{ID: "101", Title: "Test Song", DurationMS: 182500,
		Artists: []artist{{ID: "21", Name: "Test Artist"}},
		Albums:  []trackAlbum{{ID: "31", Title: "Albmu", Year: 2001}}}
	snapshot := librarySnapshot{accountUID: 42, tracks: []track{item}, saved: map[string]bool{"101": true}}
	if err := store.saveLikes(t.Context(), snapshot, now); err != nil {
		t.Fatal(err)
	}
	const recording = "85f0ac5d-4a03-4fe7-a2f2-21339fe85dec"
	const artistID = "c9620f88-343b-4a58-8d3e-073955a2ea0d"
	requests := 0
	searches := 0
	client := mockYandex(func(r *http.Request) (*http.Response, error) {
		requests++
		switch r.URL.Path {
		case "/ws/2/recording":
			searches++
			if query := r.URL.Query().Get("query"); query != `recording:"Test Song" AND artist:"Test Artist"` {
				t.Fatalf("expected a search by track title and artist, got %s", query)
			}
			return upstreamResult(200, `{"count":1,"recordings":[{"id":"`+recording+`","title":"Test Song",
				"length":182000,"artist-credit":[{"name":"Test Artist","artist":{"id":"`+artistID+`","name":"Test Artist"}}],
				"releases":[{"title":"Album","date":"2001"}]}]}`)
		case "/ws/2/recording/" + recording, "/ws/2/artist/" + artistID:
			return upstreamResult(200, `{"relations":[]}`)
		default:
			t.Fatalf("unexpected request to %s", r.URL)
			return nil, nil
		}
	}).http
	a := &app{libraryStore: store, sessions: map[string]*loginSession{
		"owner": {uid: 42, token: "test", expiresAt: now.Add(time.Hour)},
		"other": {uid: 99, token: "test", expiresAt: now.Add(time.Hour)},
	}, musicBrainz: &musicBrainzClient{http: client, musicBrainzURL: "https://musicbrainz.test/ws/2"}}
	call := collectionRequester(t, a)
	const path = "/api/collection/tracks/101/reference"
	call("GET", "/api/collection/tracks", "owner", 200)
	call("POST", path, "other", 404)
	if requests != 0 {
		t.Fatalf("external requests before the owner opened the reference: %d", requests)
	}
	first := string(call("POST", path, "owner", 200))
	if !strings.Contains(first, "https://musicbrainz.org/recording/"+recording) || strings.Contains(first, `"kind":"album"`) {
		t.Fatalf("expected a recording reference without an unconfirmed album: %s", first)
	}
	if searches != 1 {
		t.Fatalf("expected one recording search, got %d", searches)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	a.libraryStore = openTestLibrary(t, root)
	before := requests
	if got := string(call("POST", path, "owner", 200)); got != first || requests != before {
		t.Fatalf("saved reference after reopening the database: %s, requests %d vs %d", got, requests, before)
	}
}

func TestTrackReferenceUsesLinkedArticlesAndKeepsCachedTextDuringOutage(t *testing.T) {
	outage := false
	client := mockYandex(func(r *http.Request) (*http.Response, error) {
		if outage {
			return upstreamResult(502, "unavailable")
		}
		return referenceFixtureResponse(t, r)
	}).http
	item := track{ID: "101", Title: "Test Song", DurationMS: 182500,
		Artists: []artist{{ID: "21", Name: "Test Artist"}}, Albums: []trackAlbum{{ID: "31", Title: "Album", Year: 2001}}}
	a := referenceFixtureApp(t, client, item)
	call := collectionRequester(t, a)
	const path = "/api/collection/tracks/101/reference"
	found := decodeTrackReference(t, call("POST", path, "owner", 200))
	if found.Unavailable || len(found.Entries) != 3 {
		t.Fatalf("wanted a track, artist and album: %+v", found)
	}
	song := found.Entries[0].Sources[0]
	if song.Name != "Википедия о песне" || song.Language != "en" ||
		song.Text != "This is the song by Test Artist." || song.URL != "https://en.wikipedia.org/wiki/Test_Song?oldid=91" ||
		song.History != "It was written in 2000." || !strings.HasSuffix(song.HistoryURL, "#Background_and_release") ||
		song.LicenseURL != wikipediaLicense {
		t.Fatalf("wanted the verified work article with its attribution: %+v", song)
	}
	artist := found.Entries[1].Sources[0]
	if artist.Language != "ru" || artist.Text != "Тестовый исполнитель образован в 1999 году." {
		t.Fatalf("wanted the Russian artist article: %+v", artist)
	}
	if album := found.Entries[2].Sources[0]; album.Name != "MusicBrainz" || len(album.Facts) != 1 ||
		album.Facts[0] != "Первый выпуск — 2001-02-03" {
		t.Fatalf("wanted the dated release group: %+v", album)
	}

	// Expire the cached response while preserving it for the offline fallback.
	checked := time.Now().Add(-91 * 24 * time.Hour).UnixNano()
	if _, err := a.libraryStore.db.Exec("UPDATE collection_references SET checked_at_ns = ?", checked); err != nil {
		t.Fatal(err)
	}
	outage = true
	stale := decodeTrackReference(t, call("POST", path, "owner", 200))
	if !stale.Unavailable || len(stale.Entries) != 3 || stale.Entries[0].Sources[0].Text != song.Text {
		t.Fatalf("wanted saved sources during a provider outage: %+v", stale)
	}
	if len(stale.FailedSources) != 1 || stale.FailedSources[0] != "MusicBrainz" {
		t.Fatalf("wanted MusicBrainz identified as the failing source: %+v", stale.FailedSources)
	}
	var persisted int64
	if err := a.libraryStore.db.QueryRow("SELECT checked_at_ns FROM collection_references").Scan(&persisted); err != nil || persisted != checked {
		t.Fatalf("provider outage refreshed cache timestamp to %d: %v", persisted, err)
	}
}

func TestTrackReferenceSkipsCompetingRecordings(t *testing.T) {
	const candidate = `{"title":"Test Song","length":182000,"artist-credit":[{"name":"Test Artist"}],"id":`
	requests := 0
	client := mockYandex(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.Path != "/ws/2/recording" {
			t.Fatalf("ambiguous recordings should not trigger requests for specific entities: %s", r.URL)
		}
		return upstreamResult(200, `{"count":2,"recordings":[`+candidate+`"`+fixtureRecording+`"},`+candidate+`"0f379eb0-bed9-4cea-9c32-d8eddc6671f4"}]}`)
	}).http
	public := track{ID: "101", Title: "Test Song", DurationMS: 182000, Artists: []artist{{Name: "Test Artist"}}}
	version := public
	version.ID, version.Version = "103", "Live 1981"
	call := collectionRequester(t, referenceFixtureApp(t, client, public, version))
	call("POST", "/api/collection/tracks/101/reference", "", 401)
	for _, id := range []string{"101", "103", "101"} {
		body := call("POST", "/api/collection/tracks/"+id+"/reference", "owner", 200)
		if got := decodeTrackReference(t, body); got.Unavailable || len(got.Entries) != 0 {
			t.Fatalf("expected no verified references: %s", body)
		}
	}
	if requests != 2 {
		t.Fatalf("wanted the ambiguous response to be cached: %d requests", requests)
	}
}

func TestTrackReferenceLooksUpPersonalUploadsForOwner(t *testing.T) {
	searches := 0
	client := mockYandex(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/ws/2/recording" {
			searches++
		}
		return referenceFixtureResponse(t, r)
	}).http
	numeric := track{ID: "102", Title: "Test Song", Source: "UGC", DurationMS: 182000, Artists: []artist{{Name: "Test Artist"}}}
	upload := numeric
	upload.ID = "c676f738-f1d5-4c74-ad0e-dd8af5662822"
	incomplete := track{ID: "103", Title: "Unknown", Source: "UGC"}
	a := referenceFixtureApp(t, client, numeric, upload, incomplete)
	a.sessions["other"] = &loginSession{uid: 99, token: "test", expiresAt: time.Now().Add(time.Hour)}
	call := collectionRequester(t, a)
	call("GET", "/api/collection/tracks", "owner", 200)
	call("POST", "/api/collection/tracks/"+string(upload.ID)+"/reference", "other", 404)
	call("POST", "/api/collection/tracks/103/reference", "owner", 404)
	if searches != 0 {
		t.Fatalf("wanted lookup to start when the owner opens the reference, got %d searches", searches)
	}
	for _, id := range []catalogID{numeric.ID, upload.ID, upload.ID} {
		body := call("POST", "/api/collection/tracks/"+string(id)+"/reference", "owner", 200)
		result := decodeTrackReference(t, body)
		if result.Unavailable || len(result.Entries) == 0 || result.Entries[0].Sources[0].Language != "en" {
			t.Fatalf("wanted the matched song reference for upload %s: %s", id, body)
		}
	}
	if searches != 2 {
		t.Fatalf("wanted each upload reference cached after its first lookup, got %d searches", searches)
	}
}

func TestTrackReferencePrefersISRC(t *testing.T) {
	snapshot := track{ID: "101", Title: "Test Song", Artists: []artist{{Name: "Test Artist"}}}
	client := mockYandex(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/ws/2/recording":
			if got := r.URL.Query().Get("query"); got != `(recording:"Test Song" AND artist:"Test Artist") OR isrc:"USABC0100001"` {
				t.Fatalf("want one search with the title, artist and recording identifier, got %s", got)
			}
			return upstreamResult(200, `{"count":1,"recordings":[{"id":"`+fixtureRecording+`","title":"Test Song",
				"artist-credit":[{"artist":{"name":"Test Artist"}}],"isrcs":[{"id":"USABC0100001"}]}]}`)
		case "/ws/2/recording/" + fixtureRecording:
			return upstreamResult(200, `{"relations":[]}`)
		}
		t.Fatalf("unexpected provider request to %s", r.URL)
		return nil, nil
	}).http
	a := referenceFixtureApp(t, client, snapshot)
	if _, err := a.libraryStore.db.Exec(`UPDATE collection_catalog SET last_card = json_set(last_card, '$.isrc', 'US-ABC-01-00001')`); err != nil {
		t.Fatal(err)
	}
	body := collectionRequester(t, a)("POST", "/api/collection/tracks/101/reference", "owner", 200)
	if !strings.Contains(string(body), "https://musicbrainz.org/recording/"+fixtureRecording) {
		t.Fatalf("expected the recording reference: %s", body)
	}
}

func TestTrackReferencePrefersLocallyVerifiedAlbum(t *testing.T) {
	const otherRecording = "0f379eb0-bed9-4cea-9c32-d8eddc6671f4"
	searches := 0
	client := mockYandex(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/ws/2/recording":
			searches++
			return upstreamResult(200, `{"count":2,"recordings":[
				{"id":"`+otherRecording+`","title":"Test Song","length":182500,"artist-credit":[{"name":"Test Artist"}]},
				{"id":"`+fixtureRecording+`","title":"Test Song","length":182000,"artist-credit":[{"name":"Test Artist"}],
				 "releases":[{"title":"Album","date":"2001-02-03","release-group":{"id":"`+fixtureAlbum+`"}}]}]}`)
		case "/ws/2/recording/" + fixtureRecording:
			return upstreamResult(200, `{"relations":[]}`)
		}
		return referenceFixtureResponse(t, r)
	}).http
	item := track{ID: "101", Title: "Test Song", DurationMS: 182500,
		Artists: []artist{{Name: "Test Artist"}}, Albums: []trackAlbum{{Title: "Album", Year: 2001}}}
	body := collectionRequester(t, referenceFixtureApp(t, client, item))("POST", "/api/collection/tracks/101/reference", "owner", 200)
	if searches != 1 || !strings.Contains(string(body), "https://musicbrainz.org/recording/"+fixtureRecording) ||
		!strings.Contains(string(body), "https://musicbrainz.org/release-group/"+fixtureAlbum) {
		t.Fatalf("expected the recording tied to the correct album after one search, got %d searches and %s", searches, body)
	}
}

func TestTrackReferenceRetriesBusyRecordingSearch(t *testing.T) {
	for _, example := range []struct {
		name     string
		statuses []int
	}{
		{name: "recovers on second attempt", statuses: []int{503, 200}},
		{name: "recovers on third attempt", statuses: []int{429, 503, 200}},
		{name: "stops after three attempts", statuses: []int{503, 503, 503}},
		{name: "does not retry invalid request", statuses: []int{400}},
	} {
		t.Run(example.name, func(t *testing.T) {
			t.Parallel()
			var queries []string
			client := mockYandex(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/ws/2/recording" {
					return referenceFixtureResponse(t, r)
				}
				queries = append(queries, r.URL.RawQuery)
				attempt := len(queries) - 1
				if attempt >= len(example.statuses) {
					t.Fatalf("unexpected repeat of the recording search: %v", queries)
				}
				if status := example.statuses[attempt]; status != 200 {
					return upstreamResult(status, "")
				}
				return referenceFixtureResponse(t, r)
			}).http
			item := track{ID: "101", Title: "Test Song", DurationMS: 182500, Artists: []artist{{Name: "Test Artist"}}}
			body := collectionRequester(t, referenceFixtureApp(t, client, item))("POST", "/api/collection/tracks/101/reference", "owner", 200)
			if len(queries) != len(example.statuses) {
				t.Fatalf("wanted %d attempts, got %v and %s", len(example.statuses), queries, body)
			}
			for _, query := range queries[1:] {
				if query != queries[0] {
					t.Fatalf("retry changed the recording search: %v", queries)
				}
			}
			result := decodeTrackReference(t, body)
			if example.statuses[len(example.statuses)-1] == 200 {
				if result.Unavailable || len(result.Entries) == 0 {
					t.Fatalf("expected the reference after recovery: %s", body)
				}
			} else if !result.Unavailable || len(result.FailedSources) != 1 || result.FailedSources[0] != "MusicBrainz" {
				t.Fatalf("expected a reported provider failure: %s", body)
			}
		})
	}
}

func TestTrackReferenceUsesBetaWhenPrimarySearchFails(t *testing.T) {
	const mainHost, betaHost = "musicbrainz.org", "beta.musicbrainz.org"
	for _, example := range []struct {
		name               string
		mainCode, betaCode int
		hosts              []string
		found              bool
	}{
		{name: "primary succeeds", mainCode: 200, hosts: []string{mainHost}, found: true},
		{name: "bad request", mainCode: 400, hosts: []string{mainHost}},
		{name: "beta succeeds", mainCode: 502, betaCode: 200, hosts: []string{mainHost, betaHost}, found: true},
		{name: "beta succeeds after primary retries", mainCode: 503, betaCode: 200,
			hosts: []string{mainHost, mainHost, mainHost, betaHost}, found: true},
		{name: "beta is busy", mainCode: 502, betaCode: 503, hosts: []string{mainHost, betaHost}},
	} {
		t.Run(example.name, func(t *testing.T) {
			t.Parallel()
			var searches []string
			var query string
			client := mockYandex(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/ws/2/recording":
					searches = append(searches, r.URL.Host)
					if len(searches) == 1 {
						query = r.URL.RawQuery
					}
					if r.URL.RawQuery != query {
						t.Fatalf("search query changed between hosts: %s", r.URL.RawQuery)
					}
					code := example.mainCode
					if r.URL.Host == betaHost {
						code = example.betaCode
					}
					if code != 200 {
						return upstreamResult(code, "")
					}
					return upstreamResult(200, `{"count":1,"recordings":[{"id":"`+fixtureRecording+`","title":"Test Song",
						"length":182000,"artist-credit":[{"name":"Test Artist"}]}]}`)
				case "/ws/2/recording/" + fixtureRecording:
					return upstreamResult(200, `{"relations":[]}`)
				default:
					t.Fatalf("unexpected provider request to %s", r.URL)
					return nil, nil
				}
			}).http
			item := track{ID: "101", Title: "Test Song", DurationMS: 182500, Artists: []artist{{Name: "Test Artist"}}}
			a := referenceFixtureApp(t, client, item)
			a.musicBrainz.musicBrainzURL = "https://musicbrainz.org/ws/2"
			body := collectionRequester(t, a)("POST", "/api/collection/tracks/101/reference", "owner", 200)
			result := decodeTrackReference(t, body)
			if !slices.Equal(searches, example.hosts) || result.Unavailable == example.found ||
				(len(result.Entries) > 0) != example.found {
				t.Fatalf("expected requests to %v (match %t), got %v and %s", example.hosts, example.found, searches, body)
			}
		})
	}
}

func TestTrackReferenceCanShowAlbumWithoutRecording(t *testing.T) {
	client := mockYandex(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/ws/2/recording":
			return upstreamResult(200, `{"count":0,"recordings":[]}`)
		case "/ws/2/release-group":
			return upstreamResult(200, `{"count":1,"release-groups":[{"id":"`+fixtureAlbum+`","title":"Album","first-release-date":"2001",
				"artist-credit":[{"artist":{"id":"`+fixtureArtist+`","name":"Test Artist"}}]}]}`)
		}
		return referenceFixtureResponse(t, r)
	}).http
	item := track{ID: "101", Title: "Unlisted", Artists: []artist{{Name: "Test Artist"}}, Albums: []trackAlbum{{Title: "Album", Year: 2001}}}
	call := collectionRequester(t, referenceFixtureApp(t, client, item))
	found := decodeTrackReference(t, call("POST", "/api/collection/tracks/101/reference", "owner", 200))
	if found.Unavailable || len(found.Entries) != 2 || found.Entries[0].Kind != "artist" || found.Entries[1].Kind != "album" {
		t.Fatalf("expected artist and album references based on the linked release group: %+v", found)
	}
}

func TestTrackReferenceRequiresCorroboration(t *testing.T) {
	cases := []struct {
		name, title, artist string
		length, count       int
	}{
		{name: "different title", title: "Other Song", artist: "Test Artist", length: 182000, count: 1},
		{name: "different artist", title: "Test Song", artist: "Other Artist", length: 182000, count: 1},
		{name: "duration outside tolerance", title: "Test Song", artist: "Test Artist", length: 179499, count: 1},
		{name: "missing duration", title: "Test Song", artist: "Test Artist", length: 0, count: 1},
		{name: "incomplete candidates", title: "Test Song", artist: "Test Artist", length: 182000, count: 2},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			client := mockYandex(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/ws/2/recording" {
					t.Fatalf("unverified recording caused request to %s", r.URL)
				}
				body := fmt.Sprintf(`{"count":%d,"recordings":[{"id":"%s","title":%q,"length":%d,"artist-credit":[{"name":%q}]}]}`,
					test.count, fixtureRecording, test.title, test.length, test.artist)
				return upstreamResult(200, body)
			}).http
			item := track{ID: "101", Title: "Test Song", DurationMS: 182500, Artists: []artist{{Name: "Test Artist"}}}
			call := collectionRequester(t, referenceFixtureApp(t, client, item))
			result := decodeTrackReference(t, call("POST", "/api/collection/tracks/101/reference", "owner", 200))
			if result.Unavailable || len(result.Entries) != 0 {
				t.Fatalf("unverified recording returned a reference: %+v", result)
			}
		})
	}
}

func TestTrackReferenceHidesSongArticleForDifferentPerformer(t *testing.T) {
	client := mockYandex(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "www.wikidata.org" && r.URL.Query().Get("ids") == "Q123" {
			return upstreamResult(200, `{"entities":{"Q123":{"sitelinks":{"enwiki":{"title":"Test Song"}},
				"claims":{"P175":[{"mainsnak":{"datavalue":{"value":{"id":"Q876"}}}}]}}}}`)
		}
		return referenceFixtureResponse(t, r)
	}).http
	item := track{ID: "101", Title: "Test Song", DurationMS: 182500, Artists: []artist{{Name: "Test Artist"}}}
	call := collectionRequester(t, referenceFixtureApp(t, client, item))
	result := decodeTrackReference(t, call("POST", "/api/collection/tracks/101/reference", "owner", 200))
	if result.Unavailable || len(result.Entries) != 2 || len(result.Entries[0].Sources) != 1 ||
		result.Entries[0].Sources[0].Name != "MusicBrainz" {
		t.Fatalf("expected only the verified recording source for the track: %+v", result)
	}
}

func TestTrackReferenceNamesFailedSourceAndKeepsAvailableDetails(t *testing.T) {
	wikiRequests := 0
	client := mockYandex(func(r *http.Request) (*http.Response, error) {
		title := strings.ReplaceAll(r.URL.Query().Get("titles"), "_", " ")
		switch {
		case r.URL.Path == "/ws/2/artist/"+fixtureArtist:
			return upstreamResult(200, `{"relations":[{"type":"wikidata","url":{"resource":"https://www.wikidata.org/wiki/Q456"}},
				{"type":"wikipedia","url":{"resource":"https://ru.wikipedia.org/wiki/Тестовый_исполнитель"}}]}`)
		case title == "Тестовый исполнитель" || title == "Test Artist":
			wikiRequests++
			return upstreamResult(504, "upstream timeout")
		}
		return referenceFixtureResponse(t, r)
	}).http
	item := track{ID: "101", Title: "Test Song", DurationMS: 182500, Artists: []artist{{Name: "Test Artist"}}}
	call := collectionRequester(t, referenceFixtureApp(t, client, item))
	body := call("POST", "/api/collection/tracks/101/reference", "owner", 200)
	result := decodeTrackReference(t, body)
	if !result.Unavailable || len(result.Entries) != 2 || len(result.FailedSources) != 1 ||
		result.FailedSources[0] != "Википедия" {
		t.Fatalf("expected partial details and the name of the failed source: %s", body)
	}
	if wikiRequests != 2 {
		t.Fatalf("wanted one article lookup per language, got %d", wikiRequests)
	}
	if got := call("POST", "/api/collection/tracks/101/reference", "owner", 200); string(got) != string(body) || wikiRequests != 2 {
		t.Fatalf("opening the saved partial reference repeated external lookups: %s, %d article requests", got, wikiRequests)
	}
	call("POST", "/api/collection/tracks/101/reference?retry=1", "owner", 200)
	if wikiRequests != 4 {
		t.Fatalf("explicit retry didn't repeat article lookups: %d article requests", wikiRequests)
	}
}

func referenceFixtureApp(t *testing.T, client *http.Client, tracks ...track) *app {
	t.Helper()
	store := openTestLibrary(t, t.TempDir())
	now := time.Now()
	snapshot := librarySnapshot{accountUID: 42, tracks: tracks, saved: map[string]bool{}}
	for _, item := range tracks {
		snapshot.saved[string(item.ID)] = true
	}
	if err := store.saveLikes(t.Context(), snapshot, now); err != nil {
		t.Fatal(err)
	}
	return &app{libraryStore: store, sessions: map[string]*loginSession{
		"owner": {uid: 42, token: "test", expiresAt: now.Add(time.Hour)},
	}, musicBrainz: &musicBrainzClient{http: client, musicBrainzURL: "https://musicbrainz.test/ws/2"}}
}

func decodeTrackReference(t *testing.T, body []byte) trackReference {
	t.Helper()
	var result trackReference
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func referenceFixtureResponse(t *testing.T, r *http.Request) (*http.Response, error) {
	t.Helper()
	switch r.URL.Host + r.URL.Path {
	case "musicbrainz.test/ws/2/recording":
		return upstreamResult(200, `{"count":1,"recordings":[{"id":"`+fixtureRecording+`","title":"Test Song",
			"length":182000,"artist-credit":[{"artist":{"id":"`+fixtureArtist+`","name":"Test Artist"}}],
			"releases":[{"title":"Album","date":"2001-02-03","release-group":{"id":"`+fixtureAlbum+`"}}]}]}`)
	case "musicbrainz.test/ws/2/recording/" + fixtureRecording:
		return upstreamResult(200, `{"relations":[{"type":"performance","work":{"relations":[{"type":"wikidata","url":{"resource":"https://www.wikidata.org/wiki/Q123"}}]}}]}`)
	case "musicbrainz.test/ws/2/artist/" + fixtureArtist:
		return upstreamResult(200, `{"relations":[{"type":"wikidata","url":{"resource":"https://www.wikidata.org/wiki/Q456"}}]}`)
	case "musicbrainz.test/ws/2/release-group/" + fixtureAlbum:
		return upstreamResult(200, `{"title":"Album","first-release-date":"2001-02-03","relations":[]}`)
	case "www.wikidata.org/w/api.php":
		if r.URL.Query().Get("ids") == "Q456" {
			return upstreamResult(200, `{"entities":{"Q456":{"sitelinks":{"ruwiki":{"title":"Тестовый исполнитель"},"enwiki":{"title":"Test Artist"}},
				"claims":{"P571":[{"mainsnak":{"datavalue":{"value":{"time":"+1999-00-00T00:00:00Z","precision":9}}}}]}}}}`)
		}
		return upstreamResult(200, `{"entities":{"Q123":{"sitelinks":{"ruwiki":{"title":"Тестовая песня"},"enwiki":{"title":"Test Song"}},
			"claims":{"P175":[{"mainsnak":{"datavalue":{"value":{"id":"Q456"}}}}]}}}}`)
	case "ru.wikipedia.org/w/api.php":
		if r.URL.Query().Get("titles") == "Тестовый исполнитель" {
			return upstreamResult(200, `{"query":{"pages":[{"title":"Тестовый исполнитель","extract":"Тестовый исполнитель образован в 1999 году.","pageprops":{"wikibase_item":"Q456"}}]}}`)
		}
		return upstreamResult(200, `{"query":{"pages":[{"title":"Одноимённая песня","extract":"Не та песня","pageprops":{"wikibase_item":"Q999"}}]}}`)
	case "en.wikipedia.org/w/api.php":
		if r.URL.Query().Get("exsectionformat") != "wiki" {
			t.Error("expected plain text with wiki-style section headings")
		}
		return upstreamResult(200, `{"query":{"pages":[{"title":"Test Song","lastrevid":91,"pageprops":{"wikibase_item":"Q123"},
			"extract":"This is the song by Test Artist.\n\n== Background and release ==\nIt was written in 2000."}]}}`)
	}
	t.Errorf("unexpected provider request to %s", r.URL)
	return upstreamResult(500, "unexpected request")
}
