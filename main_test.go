package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestLoginAndLibrary(t *testing.T) {
	offline := false
	upstream := testTransport(func(r *http.Request) (*http.Response, error) {
		if offline {
			t.Errorf("cached dashboard unexpectedly called Yandex: %s", r.URL.Path)
		}
		w := httptest.NewRecorder()
		var response string
		switch r.URL.Path {
		case "/device/code":
			if r.FormValue("scope") != "music:read login:info login:avatar" || r.Form.Has("optional_scope") {
				t.Error("device request must require only playlist and profile access")
			}
			response = `{"device_code":"private-code","user_code":"PUBLIC","interval":1,"expires_in":300}`
		case "/token":
			if r.FormValue("code") != "private-code" || r.FormValue("grant_type") != "device_code" {
				t.Error("unexpected token request")
			}
			response = `{"access_token":"private-token","expires_in":3600,"scope":"music:read login:info login:avatar"}`
		case "/info":
			if r.Host != "login.test" || r.URL.Query().Get("format") != "json" || r.Header.Get("Authorization") != "OAuth private-token" {
				t.Error("unexpected profile request")
			}
			response = `{"display_name":"Меломан","login":"meloman","default_avatar_id":"123456","is_avatar_empty":false,"default_email":"private@example.test"}`
		case "/account/status":
			if r.Header.Get("Authorization") != "OAuth private-token" {
				t.Error("music API did not receive the session token")
			}
			response = `{"result":{"account":{"uid":42}}}`
		case "/users/42/likes/tracks":
			response = `{"result":{"library":{"tracks":[{"id":"1","albumId":10,"timestamp":"2025-12-31T22:00:00Z"},
				{"id":2},{"id":"2","timestamp":"2026-03-12T15:00:00.145+03:00"},
				{"id":3,"timestamp":"2026-01-15T11:00:00Z"},{"id":4,"timestamp":"unknown"}]}}}`
		case "/genres":
			response = `{"result":[{"id":"allrock","title":"Рок","subGenres":[{"id":"rock","title":"Рок из каталога"}]}]}`
		case "/tracks":
			if r.Header.Get("Authorization") != "" || r.Method != http.MethodPost || r.FormValue("track-ids") != "1:10,2,3,4" {
				t.Error("unexpected track lookup")
			}
			response = `{"result":[{"id":1,"title":"Первый трек","albums":[{"genre":"rock","year":2019},{"releaseDate":"1998-06-12T00:00:00+04:00"}],"artists":[{"id":1,"name":"А"},{"id":"1","name":"А"},{"id":2,"name":"Б"}]},{"id":"2","title":"Весенний трек","albums":[{"year":2003}],"artists":[{"id":1,"name":"А","genres":["электроника"]}]},{"id":4,"title":"Без даты","albums":[{"year":0,"releaseDate":"нет даты"}],"artists":[{"id":2,"name":"Б"}]}]}`
		default:
			http.NotFound(w, r)
			return w.Result(), nil
		}
		_, _ = io.WriteString(w, response)
		return w.Result(), nil
	})

	root := t.TempDir()
	newApp := func() *app {
		store, err := openSessionStore(root)
		if err != nil {
			t.Fatal(err)
		}
		library, err := openLibraryStore(root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = library.db.Close() })
		return &app{
			yandex: yandex{
				http: &http.Client{Transport: upstream}, musicURL: "https://music.test",
				oauthURL: "https://oauth.test", profileURL: "https://login.test",
			},
			sessions: make(map[string]*loginSession), sessionStore: store, libraryStore: library,
		}
	}
	a := newApp()
	handler := a.handler()
	call := func(method, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	if w := call("GET", "/api/stats", nil); w.Code != 401 {
		t.Fatalf("unauthenticated stats returned %d", w.Code)
	}
	login := call("POST", "/api/login", nil)
	cookies := login.Result().Cookies()
	if login.Code != 200 || len(cookies) != 1 || !cookies[0].HttpOnly ||
		strings.Contains(login.Body.String(), "private-code") {
		t.Fatalf("invalid login response %d: %s", login.Code, login.Body)
	}
	cookie := cookies[0]
	if w := call("POST", "/api/login/status", cookie); w.Code != 202 {
		t.Fatalf("poll before interval returned %d", w.Code)
	}
	a.sessions[cookie.Value].nextPoll = time.Now().Add(-time.Second)
	confirmed := call("POST", "/api/login/status", cookie)
	if confirmed.Code != 200 || strings.Contains(confirmed.Body.String(), "private-token") {
		t.Fatalf("invalid confirmation %d: %s", confirmed.Code, confirmed.Body)
	}
	finalCookies := confirmed.Result().Cookies()
	if len(finalCookies) != 1 || finalCookies[0].Value != cookie.Value || !finalCookies[0].HttpOnly ||
		finalCookies[0].MaxAge < 3500 || finalCookies[0].MaxAge > 3600 || finalCookies[0].Expires.Before(time.Now()) {
		t.Fatal("confirmation must renew the opaque cookie for the actual token lifetime")
	}
	cookie = finalCookies[0]
	if err := a.libraryStore.db.Close(); err != nil {
		t.Fatal(err)
	}
	a = newApp()
	handler = a.handler()

	if w := call("GET", "/api/stats", cookie); w.Code != 404 {
		t.Fatalf("uncached stats returned %d: %s", w.Code, w.Body)
	}
	if w := call("POST", "/api/stats/refresh", cookie); w.Code != 200 {
		t.Fatalf("first import returned %d: %s", w.Code, w.Body)
	}
	if err := a.libraryStore.db.Close(); err != nil {
		t.Fatal(err)
	}
	offline = true
	a = newApp()
	handler = a.handler()
	w := call("GET", "/api/stats", cookie)
	var stats timelineOverview
	if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil || w.Code != 200 {
		t.Fatalf("invalid stats response %d: %s", w.Code, w.Body)
	}
	if stats.Tracks != 4 || stats.ArtistCount != 2 || stats.GenreCount != 2 || stats.MissingTracks != 1 ||
		len(stats.Genres) != 3 || stats.Genres[1].Name != "Рок из каталога" || len(stats.Artists) != 2 || stats.Artists[0] != (namedCount{"А", 2}) {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if stats.Undated != 1 || len(stats.Months) != 3 ||
		stats.Months[0] != (monthLikes{"2026-01", 2}) ||
		stats.Months[1] != (monthLikes{"2026-02", 0}) ||
		stats.Months[2] != (monthLikes{"2026-03", 1}) {
		t.Fatalf("unexpected timeline: %+v", stats)
	}
	if want := []namedCount{{"1990-е", 1}, {"2000-е", 1}, {"Без года", 2}}; !slices.Equal(stats.Decades, want) {
		t.Fatalf("unexpected release decades: %+v", stats.Decades)
	}
	w = call("GET", "/api/stats/month/2026-01", cookie)
	var month monthReport
	if err := json.Unmarshal(w.Body.Bytes(), &month); err != nil || w.Code != 200 ||
		month.Tracks != 2 || month.ArtistCount != 2 || month.GenreCount != 1 ||
		month.MissingTracks != 1 || len(month.Entries) != 2 || month.Entries[0].ID != "3" ||
		month.Entries[1].Title != "Первый трек" || len(month.Entries[1].Artists) != 2 {
		t.Fatalf("unexpected January report %d: %s", w.Code, w.Body)
	}
	if want := []namedCount{{"1990-е", 1}, {"Без года", 1}}; !slices.Equal(month.Decades, want) {
		t.Fatalf("unexpected January release decades: %+v", month.Decades)
	}
	w = call("GET", "/api/stats/month/2026-02", cookie)
	if err := json.Unmarshal(w.Body.Bytes(), &month); err != nil || w.Code != 200 || month.Tracks != 0 || len(month.Entries) != 0 || month.Decades == nil || len(month.Decades) != 0 {
		t.Fatalf("unexpected empty month %d: %s", w.Code, w.Body)
	}
	if w := call("GET", "/api/stats/month/invalid", cookie); w.Code != 400 {
		t.Fatalf("invalid month returned %d", w.Code)
	}
	if w := call("GET", "/api/stats/month/2026-01", nil); w.Code != 401 {
		t.Fatalf("unauthenticated month returned %d", w.Code)
	}
	profileResponse := call("GET", "/api/profile", cookie)
	var profile listenerProfile
	if err := json.Unmarshal(profileResponse.Body.Bytes(), &profile); err != nil || profileResponse.Code != 200 ||
		profile.Name != "Меломан" || profile.Login != "meloman" ||
		profile.AvatarURL != "https://avatars.yandex.net/get-yapic/123456/islands-68" ||
		strings.Contains(profileResponse.Body.String(), "private@example.test") {
		t.Fatalf("unexpected returned profile %d: %s", profileResponse.Code, profileResponse.Body)
	}
	if w := call("POST", "/api/logout", cookie); w.Code != 204 {
		t.Fatalf("logout returned %d", w.Code)
	}
	if err := a.libraryStore.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := newApp()
	likes, err := loadActiveLikes(t.Context(), reopened.libraryStore.db, 42)
	if err != nil || len(likes) != 4 || likes["1"].IsZero() || !likes["4"].IsZero() {
		t.Fatalf("dashboard load did not persist account likes: %v, %v", likes, err)
	}
	handler = reopened.handler()
	if w := call("GET", "/api/stats", cookie); w.Code != 401 {
		t.Fatalf("stats after logout returned %d", w.Code)
	}
}

func TestIncompleteLikesDoNotChangeSavedLibrary(t *testing.T) {
	store := openTestLibrary(t, t.TempDir())
	previous := time.Now().Add(-time.Hour)
	if err := store.saveLikes(t.Context(), librarySnapshot{accountUID: 42, saved: map[string]bool{"1": true}}, previous); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, likes string }{
		{"missing library", `{"result":{}}`},
		{"missing tracks", `{"result":{"library":{}}}`},
		{"null tracks", `{"result":{"library":{"tracks":null}}}`},
		{"missing track ID", `{"result":{"library":{"tracks":[{}]}}}`},
		{"count mismatch", `{"result":{"library":{"count":2,"tracks":[]}}}`},
		{"more pages", `{"result":{"library":{"hasMore":true,"tracks":[]}}}`},
		{"wrong account", `{"result":{"library":{"uid":43,"tracks":[]}}}`},
		{"truncated JSON", `{"result":{"library":{"tracks":[]}`},
		{"trailing content", `{"result":{"library":{"tracks":[]}}}{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := testTransport(func(r *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				switch r.URL.Path {
				case "/account/status":
					_, _ = io.WriteString(w, `{"result":{"account":{"uid":42}}}`)
				case "/users/42/likes/tracks":
					_, _ = io.WriteString(w, tc.likes)
				default:
					t.Fatalf("unexpected upstream path: %s", r.URL.Path)
				}
				return w.Result(), nil
			})
			a := &app{
				yandex:       yandex{http: &http.Client{Transport: upstream}, musicURL: "https://music.test"},
				libraryStore: store,
				sessions:     map[string]*loginSession{"test-session": {token: "test-token", expiresAt: time.Now().Add(time.Hour)}},
			}
			r := httptest.NewRequest("POST", "/api/stats/refresh", nil)
			r.AddCookie(&http.Cookie{Name: cookieName, Value: "test-session"})
			w := httptest.NewRecorder()
			a.handler().ServeHTTP(w, r)
			if w.Code != http.StatusBadGateway {
				t.Fatalf("stats returned %d: %s", w.Code, w.Body)
			}
			assertLikes(t, store, 42, map[string]time.Time{"1": {}})
			assertSync(t, store, 42, likesSource, previous)
		})
	}
}

func TestExpectedScopes(t *testing.T) {
	if !(tokenResponse{}).hasScopes(requestedScope) {
		t.Error("Yandex omits scope when the requested grants are unchanged")
	}
	for _, tc := range []struct {
		scope   string
		allowed bool
	}{
		{"login:avatar music:read login:info", true},
		{"music:read", false},
		{"music:read login:info", false},
		{"music:read login:info login:avatar payments:all", false},
		{"music:read login:info login:avatar music:write", false},
		{"", false},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			token := tokenResponse{Scope: &tc.scope}
			if allowed := token.hasScopes(requestedScope); allowed != tc.allowed {
				t.Fatalf("allowed = %v, want %v", allowed, tc.allowed)
			}
		})
	}
}
