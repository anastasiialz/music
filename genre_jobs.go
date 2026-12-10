package main

import (
	"context"
	"net/http"
	"reflect"
	"sort"
	"sync"
	"time"
)

type genreProgress struct {
	Total      int          `json:"total"`
	Cached     int          `json:"cached"`
	Checked    int          `json:"checked"`
	Classified int          `json:"classified"`
	Failed     int          `json:"failed"`
	GenreCount int          `json:"genreCount"`
	Genres     []namedCount `json:"genres"`
	Done       bool         `json:"done"`
	Message    string       `json:"message,omitempty"`
}

type genreJob struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	progress genreProgress
	counts   map[string]int
}

func (j *genreJob) result() genreProgress {
	j.mu.Lock()
	defer j.mu.Unlock()
	result := j.progress
	result.GenreCount = len(j.counts)
	result.Genres = make([]namedCount, 0, len(j.counts)+1)
	for name, count := range j.counts {
		result.Genres = append(result.Genres, namedCount{name, count})
	}
	sort.Slice(result.Genres, func(i, k int) bool {
		a, b := result.Genres[i], result.Genres[k]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Name < b.Name
	})
	if unknown := result.Checked - result.Classified - result.Failed; unknown > 0 {
		result.Genres = append(result.Genres, namedCount{unknownGenre, unknown})
	}
	return result
}

func (s *loginSession) clearGenreJob() {
	if s.genreJob != nil {
		s.genreJob.cancel()
		s.genreJob = nil
	}
}

func (s *loginSession) saveLibrary(library librarySnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.library != nil && !reflect.DeepEqual(*s.library, library) {
		s.clearGenreJob()
	}
	s.library = &library
}

func (a *app) externalGenres(w http.ResponseWriter, r *http.Request) {
	s := a.session(r)
	if s == nil {
		problem(w, 401, "Войдите через Яндекс, чтобы посмотреть коллекцию.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == "" || time.Now().After(s.expiresAt) {
		problem(w, 401, "Войдите через Яндекс, чтобы посмотреть коллекцию.")
		return
	}
	if s.library == nil {
		problem(w, 409, "Сначала загрузите коллекцию из Яндекс Музыки.")
		return
	}
	job := s.genreJob
	if r.Method == http.MethodPost && (job == nil || (r.URL.Query().Get("retry") == "1" && job.result().Done)) {
		library := *s.library
		ctx, cancel := context.WithDeadline(context.Background(), s.expiresAt)
		job = &genreJob{cancel: cancel, counts: make(map[string]int)}
		job.progress.Total = library.stats.Tracks
		s.genreJob = job
		go a.musicBrainz.analyze(ctx, library, job, a.genreDataDir)
	}
	if job == nil {
		problem(w, 404, "Обработка ещё не запускалась.")
		return
	}
	respond(w, 200, job.result())
}

func (s *musicBrainzClient) analyze(ctx context.Context, library librarySnapshot, job *genreJob, cacheRoot string) {
	defer job.cancel()
	defer func() {
		job.mu.Lock()
		job.progress.Done = true
		job.mu.Unlock()
	}()

	store, err := openGenreStore(cacheRoot, library.accountUID)
	if err != nil {
		job.stop("Не удалось открыть хранилище MusicBrainz. Обработка приостановлена.")
		return
	}

	tracks := make(map[string]track, len(library.tracks))
	for _, t := range library.tracks {
		if library.saved[string(t.ID)] {
			tracks[string(t.ID)] = t
		}
	}
	ids := make([]string, 0, len(library.saved))
	for id := range library.saved {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	type pendingTrack struct {
		track track
		key   string
	}
	pending := make([]pendingTrack, 0, len(tracks))
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		entry, exists := tracks[id]
		if !exists {
			job.addResult("", false, false)
			continue
		}
		key := genreCacheKey(entry)
		genre, found, err := store.lookup(key)
		if err != nil {
			job.stop("Не удалось прочитать сохранённые результаты MusicBrainz. Обработка приостановлена.")
			return
		}
		if found {
			job.addResult(genre, true, false)
		} else {
			pending = append(pending, pendingTrack{entry, key})
		}
	}

	albums := make(map[string]string)
	consecutiveErrors := 0
	for _, item := range pending {
		if ctx.Err() != nil {
			return
		}
		genre, err := s.musicBrainz(ctx, item.track, albums)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			job.addResult("", false, true)
			consecutiveErrors++
			if consecutiveErrors >= 3 {
				job.stop("MusicBrainz не отвечает или отклоняет запросы. Проверенные треки сохранены. Можно продолжить обработку.")
				return
			}
			continue
		}
		if err := store.save(item.key, genre); err != nil {
			job.stop("Не удалось сохранить результат MusicBrainz. Обработка приостановлена.")
			return
		}
		job.addResult(genre, false, false)
		consecutiveErrors = 0
	}
}

func (j *genreJob) addResult(genre string, cached, failed bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.progress.Checked++
	if cached {
		j.progress.Cached++
	}
	if failed {
		j.progress.Failed++
	}
	if genre != "" {
		j.counts[genre]++
		j.progress.Classified++
	}
}

func (j *genreJob) stop(message string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.progress.Message = message
}
