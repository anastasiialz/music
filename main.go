package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

//go:embed web/*
var assets embed.FS

const (
	cookieName    = "music_session"
	loginLifetime = 12 * time.Hour
)

type loginSession struct {
	mu        sync.Mutex
	code      deviceCode
	nextPoll  time.Time
	token     string
	profile   listenerProfile
	expiresAt time.Time
	library   *librarySnapshot
	genreJob  *genreJob
}

type app struct {
	yandex       yandex
	musicBrainz  *musicBrainzClient
	genreDataDir string
	sessionStore sessionStore
	libraryStore *libraryStore
	mu           sync.Mutex
	sessions     map[string]*loginSession
}

func randomID() string {
	var bytes [24]byte
	rand.Read(bytes[:])
	return hex.EncodeToString(bytes[:])
}

func sessionID(r *http.Request) string {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (a *app) session(r *http.Request) *loginSession {
	id := sessionID(r)
	if id == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[id]; s != nil {
		return s
	}
	s := a.sessionStore.load(id, time.Now())
	if s != nil {
		a.sessions[id] = s
	}
	return s
}

func (a *app) deleteSession(r *http.Request) error {
	id := sessionID(r)
	if id == "" {
		return nil
	}
	s := a.session(r)
	if s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.sessionStore.remove(id); err != nil {
		return err
	}
	if s != nil {
		s.clearGenreJob()
		s.token = ""
		s.expiresAt = time.Time{}
	}
	delete(a.sessions, id)
	return nil
}

func writeCookie(w http.ResponseWriter, r *http.Request, id string, maxAge int) {
	cookie := &http.Cookie{
		Name: cookieName, Value: id, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: maxAge,
	}
	if maxAge > 0 {
		cookie.Expires = time.Now().Add(time.Duration(maxAge) * time.Second)
	}
	http.SetCookie(w, cookie)
}

func writeLoginCookie(w http.ResponseWriter, r *http.Request, expiresAt time.Time) {
	seconds := max(1, int((time.Until(expiresAt)+time.Second-1)/time.Second))
	writeCookie(w, r, sessionID(r), seconds)
}

func respond(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func problem(w http.ResponseWriter, status int, message string) {
	respond(w, status, map[string]string{"message": message})
}

func (a *app) startLogin(w http.ResponseWriter, r *http.Request) {
	code, err := a.yandex.start(r.Context())
	if err != nil {
		problem(w, 502, "Яндекс не выдал код входа. Попробуйте ещё раз.")
		return
	}
	interval := time.Duration(max(1, code.Interval)) * time.Second
	now := time.Now()
	s := &loginSession{
		code: code, nextPoll: now.Add(interval),
		expiresAt: now.Add(time.Duration(code.ExpiresIn) * time.Second),
	}
	id := randomID()
	if err := a.deleteSession(r); err != nil {
		problem(w, 500, "Не удалось завершить предыдущую сессию.")
		return
	}
	a.mu.Lock()
	for key, candidate := range a.sessions {
		if candidate.mu.TryLock() {
			expired := now.After(candidate.expiresAt)
			if expired {
				candidate.clearGenreJob()
			}
			candidate.mu.Unlock()
			if expired {
				delete(a.sessions, key)
			}
		}
	}
	if len(a.sessions) >= 512 {
		a.mu.Unlock()
		problem(w, 503, "Слишком много активных сессий. Попробуйте позже.")
		return
	}
	a.sessions[id] = s
	a.mu.Unlock()

	writeCookie(w, r, id, 0)
	respond(w, 200, map[string]any{
		"userCode": code.UserCode, "interval": max(1, code.Interval),
		"verificationUrl": "https://oauth.yandex.ru/device",
	})
}

func (a *app) pollLogin(w http.ResponseWriter, r *http.Request) {
	s := a.session(r)
	if s == nil {
		problem(w, 410, "Срок действия кода истёк. Запросите новый.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if now.After(s.expiresAt) {
		problem(w, 410, "Срок действия кода истёк. Запросите новый.")
		return
	}
	if s.token != "" {
		writeLoginCookie(w, r, s.expiresAt)
		respond(w, 200, map[string]bool{"ready": true})
		return
	}
	if now.Before(s.nextPoll) {
		respond(w, 202, map[string]bool{"ready": false})
		return
	}
	s.nextPoll = now.Add(time.Duration(max(1, s.code.Interval)) * time.Second)
	token, err := a.yandex.poll(r.Context(), s.code.DeviceCode)
	if err != nil {
		problem(w, 502, "Сейчас не удалось проверить код. Попробуйте ещё раз.")
		return
	}
	switch token.Error {
	case "authorization_pending":
		respond(w, 202, map[string]bool{"ready": false})
		return
	case "slow_down":
		s.code.Interval = max(1, s.code.Interval) + 5
		s.nextPoll = now.Add(time.Duration(s.code.Interval) * time.Second)
		respond(w, 202, map[string]bool{"ready": false})
		return
	case "expired_token", "invalid_grant":
		problem(w, 410, "Срок действия кода истёк. Запросите новый.")
		return
	case "access_denied":
		problem(w, 403, "Доступ не подтверждён. Можно начать вход заново.")
		return
	}
	if token.Error != "" || token.AccessToken == "" {
		problem(w, 502, "Яндекс не завершил вход. Попробуйте ещё раз.")
		return
	}
	if !token.hasExpectedScopes() {
		s.expiresAt = now
		problem(w, 403, "Яндекс вернул другой набор прав. Вход остановлен.")
		return
	}
	profile := a.yandex.profile(r.Context(), token.AccessToken)
	maxAge := loginLifetime
	if token.ExpiresIn > 0 {
		maxAge = min(maxAge, time.Duration(token.ExpiresIn)*time.Second)
	}
	expiresAt := now.Add(maxAge)
	if err := a.sessionStore.save(sessionID(r), token.AccessToken, profile, expiresAt); err != nil {
		s.expiresAt = now
		problem(w, 500, "Не удалось сохранить вход. Попробуйте войти ещё раз.")
		return
	}
	s.profile = profile
	s.token = token.AccessToken
	s.code = deviceCode{}
	s.expiresAt = expiresAt
	writeLoginCookie(w, r, expiresAt)
	respond(w, 200, map[string]bool{"ready": true})
}

func (a *app) sessionData(r *http.Request) (string, listenerProfile) {
	s := a.session(r)
	if s == nil {
		return "", listenerProfile{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().After(s.expiresAt) {
		return "", listenerProfile{}
	}
	return s.token, s.profile
}

func (a *app) profile(w http.ResponseWriter, r *http.Request) {
	token, profile := a.sessionData(r)
	if token == "" {
		problem(w, 401, "Войдите через Яндекс, чтобы посмотреть коллекцию.")
		return
	}
	respond(w, 200, profile)
}

func (a *app) stats(w http.ResponseWriter, r *http.Request) {
	token, _ := a.sessionData(r)
	if token == "" {
		problem(w, 401, "Войдите через Яндекс, чтобы посмотреть коллекцию.")
		return
	}
	observedAt := time.Now()
	library, err := a.yandex.library(r.Context(), token)
	switch {
	case errors.Is(err, errUnauthorized):
		if err := a.deleteSession(r); err == nil {
			writeCookie(w, r, "", -1)
		}
		problem(w, 401, "Сессия Яндекса завершилась. Войдите ещё раз.")
	case err != nil:
		problem(w, 502, "Не удалось загрузить коллекцию из Яндекс Музыки.")
	default:
		if err := a.libraryStore.saveLikes(r.Context(), library, observedAt); err != nil {
			log.Printf("Cannot save likes snapshot: %v", err)
			problem(w, 500, "Не удалось сохранить коллекцию. Попробуйте ещё раз.")
			return
		}
		if s := a.session(r); s != nil {
			s.saveLibrary(library)
		}
		respond(w, 200, library.overview())
	}
}

func (a *app) handler() http.Handler {
	web, err := fs.Sub(assets, "web")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(web))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/login", a.startLogin)
	mux.HandleFunc("POST /api/login/status", a.pollLogin)
	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		if err := a.deleteSession(r); err != nil {
			problem(w, 500, "Не удалось завершить сессию. Попробуйте снова.")
			return
		}
		writeCookie(w, r, "", -1)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/profile", a.profile)
	mux.HandleFunc("GET /api/stats", a.stats)
	mux.HandleFunc("GET /api/stats/month/{month}", a.monthStats)
	mux.HandleFunc("GET /api/genres/musicbrainz", a.externalGenres)
	mux.HandleFunc("POST /api/genres/musicbrainz", a.externalGenres)
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' https://avatars.yandex.net https://avatars.mds.yandex.net; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		protected.ServeHTTP(w, r)
	})
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func main() {
	clientSecret := strings.TrimSpace(os.Getenv("YANDEX_CLIENT_SECRET"))
	if clientSecret == "" {
		log.Fatal("Set YANDEX_CLIENT_SECRET to start My Music Library")
	}
	dataDir := env("MUSIC_DATA_DIR", ".music-cache")
	sessions, err := openSessionStore(dataDir)
	if err != nil {
		log.Fatalf("Cannot open the session store: %v", err)
	}
	library, err := openLibraryStore(dataDir)
	if err != nil {
		log.Fatalf("Cannot open the library store: %v", err)
	}
	// The community client uses the published Android OAuth device-flow credentials.
	// See https://ym.marshal.dev/token/ for the upstream implementation.
	a := &app{
		yandex: yandex{
			http: &http.Client{
				Timeout:       15 * time.Second,
				CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
			},
			oauthURL:     "https://oauth.yandex.ru",
			musicURL:     "https://api.music.yandex.net",
			profileURL:   "https://login.yandex.ru",
			clientID:     env("YANDEX_CLIENT_ID", "23cabbbdc6cd418abb4b39c32c41195d"),
			clientSecret: clientSecret,
		},
		musicBrainz: &musicBrainzClient{
			http: &http.Client{
				Timeout:       12 * time.Second,
				CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
			},
			musicBrainzURL:       strings.TrimRight(env("MUSICBRAINZ_BASE_URL", "https://musicbrainz.org/ws/2"), "/"),
			musicBrainzUserAgent: env("MUSICBRAINZ_USER_AGENT", "MyMusicLibrary/1.1 (local personal music analytics)"),
			rate:                 requestPacer{interval: 1050 * time.Millisecond},
		},
		genreDataDir: dataDir,
		sessionStore: sessions,
		libraryStore: library,
		sessions:     make(map[string]*loginSession),
	}
	server := &http.Server{
		Addr: env("LISTEN_ADDR", "127.0.0.1:8080"), Handler: a.handler(),
		ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second,
	}
	log.Printf("My Music Library listening on %s", server.Addr)
	log.Fatal(server.ListenAndServe())
}
