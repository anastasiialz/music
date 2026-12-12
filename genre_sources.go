package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
)

const musicBrainzDefaultURL = "https://musicbrainz.org/ws/2"

type musicBrainzHTTPError int

func (status musicBrainzHTTPError) Error() string {
	return fmt.Sprintf("MusicBrainz HTTP %d", status)
}

type musicBrainzClient struct {
	http                                 *http.Client
	musicBrainzURL, musicBrainzUserAgent string
	rate                                 requestPacer
}

// The MusicBrainz request interval is shared across sessions.
type requestPacer struct {
	mu       sync.Mutex
	next     time.Time
	interval time.Duration
}

func (p *requestPacer) wait(ctx context.Context) error {
	for {
		p.mu.Lock()
		delay := time.Until(p.next)
		if delay <= 0 && ctx.Err() == nil {
			p.next = time.Now().Add(p.interval)
			p.mu.Unlock()
			return nil
		}
		p.mu.Unlock()
		timer := time.NewTimer(max(0, delay))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (p *requestPacer) deferRequests(delay time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if next := time.Now().Add(delay); next.After(p.next) {
		p.next = next
	}
}

func (s *musicBrainzClient) open(ctx context.Context, endpoint string, query url.Values, maxAttempts int) (io.ReadCloser, error) {
	endpoint += "?" + query.Encode()
	for attempt := 0; ; attempt++ {
		if err := s.rate.wait(ctx); err != nil {
			return nil, err
		}
		resp, err := s.requestMusicBrainz(ctx, endpoint)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == 200 {
			return resp.Body, nil
		}
		resp.Body.Close()
		if resp.StatusCode != 429 && resp.StatusCode != 503 {
			return nil, musicBrainzHTTPError(resp.StatusCode)
		}
		s.rate.deferRequests(musicBrainzRetryDelay(resp.Header.Get("Retry-After"), attempt))
		if attempt+1 == maxAttempts {
			return nil, musicBrainzHTTPError(resp.StatusCode)
		}
	}
}

func (s *musicBrainzClient) requestMusicBrainz(ctx context.Context, endpoint string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", s.musicBrainzUserAgent)
	return s.http.Do(req)
}

func musicBrainzRetryDelay(retryAfter string, attempt int) time.Duration {
	delay := time.Duration(2<<attempt) * time.Second
	if seconds, err := time.ParseDuration(retryAfter + "s"); err == nil {
		return max(delay, seconds)
	}
	if until, err := http.ParseTime(retryAfter); err == nil {
		return max(delay, time.Until(until))
	}
	return delay
}

func (s *musicBrainzClient) get(ctx context.Context, endpoint string, query url.Values, out any) error {
	return s.getWithAttempts(ctx, endpoint, query, out, 3)
}

func (s *musicBrainzClient) getWithAttempts(ctx context.Context, endpoint string, query url.Values, out any, attempts int) error {
	body, err := s.open(ctx, endpoint, query, attempts)
	if err != nil {
		return err
	}
	defer body.Close()
	return json.NewDecoder(io.LimitReader(body, 4<<20)).Decode(out)
}

type musicBrainzRelease struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Group struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	} `json:"release-group"`
}

type musicBrainzRecording struct {
	ID           string               `json:"id"`
	Title        string               `json:"title"`
	Length       int                  `json:"length"`
	Releases     []musicBrainzRelease `json:"releases"`
	ArtistCredit []struct {
		Name string `json:"name"`
	} `json:"artist-credit"`
}

func (s *musicBrainzClient) musicBrainz(ctx context.Context, t track, albums map[string]string) (string, error) {
	title, artist := trackIdentity(t)
	if title == "" || artist == "" {
		return "", nil
	}
	quote := strings.NewReplacer("\\", "\\\\", "\"", "\\\"")
	artistQuery := fmt.Sprintf("artist:\"%s\"", quote.Replace(artist))
	query := fmt.Sprintf("recording:\"%s\" AND %s", quote.Replace(title), artistQuery)
	if t.DurationMS > 0 {
		query += fmt.Sprintf(" AND dur:[%d TO %d]", max(0, t.DurationMS-5000), t.DurationMS+5000)
	}
	var match musicBrainzRecording
	var err error
	for _, album := range t.Albums {
		if strings.TrimSpace(album.Title) == "" {
			continue
		}
		albumQuery := query + fmt.Sprintf(" AND release:\"%s\"", quote.Replace(album.Title))
		match, err = s.searchRecording(ctx, albumQuery, t, title, artist)
		if err != nil {
			return "", err
		}
		if hasMatchingRelease(t, match.Releases) {
			break
		}
		match = musicBrainzRecording{}
	}
	if match.ID == "" {
		match, err = s.searchRecording(ctx, query, t, title, artist)
		if err != nil || match.ID == "" {
			return "", err
		}
	}
	var recording struct {
		Genres   []namedCount         `json:"genres"`
		Releases []musicBrainzRelease `json:"releases"`
	}
	err = s.get(ctx, s.musicBrainzURL+"/recording/"+url.PathEscape(match.ID), url.Values{
		"inc": {"genres+releases+release-groups"}, "fmt": {"json"},
	}, &recording)
	if err != nil {
		return "", err
	}
	if genre := bestGenre(recording.Genres); genre != "" {
		return genre, nil
	}
	for _, album := range t.Albums {
		albumKey := textKey(album.Title)
		if albumKey == "" {
			continue
		}
		for _, release := range append(recording.Releases, match.Releases...) {
			path := "/release-group/" + url.PathEscape(release.Group.ID)
			if release.Group.ID == "" {
				path = "/release/" + url.PathEscape(release.ID)
			}
			if (release.ID == "" && release.Group.ID == "") ||
				!release.matches(albumKey) {
				continue
			}
			genre, ok := albums[path]
			if !ok {
				var result struct {
					Genres []namedCount `json:"genres"`
				}
				err := s.get(ctx, s.musicBrainzURL+path, url.Values{
					"inc": {"genres"}, "fmt": {"json"},
				}, &result)
				if err != nil {
					return "", err
				}
				genre = bestGenre(result.Genres)
				albums[path] = genre
			}
			if genre != "" {
				return genre, nil
			}
		}
	}
	return "", nil
}

func (s *musicBrainzClient) searchRecording(ctx context.Context, query string, t track, title, artist string) (musicBrainzRecording, error) {
	var result struct {
		Recordings []musicBrainzRecording `json:"recordings"`
	}
	err := s.get(ctx, s.musicBrainzURL+"/recording", url.Values{
		"query": {query}, "limit": {"5"}, "fmt": {"json"},
	}, &result)
	if err != nil {
		return musicBrainzRecording{}, err
	}
	var match musicBrainzRecording
	best := 10002
	for _, recording := range result.Recordings {
		if recording.ID == "" || textKey(recording.Title) != textKey(title) ||
			len(recording.ArtistCredit) == 0 || textKey(recording.ArtistCredit[0].Name) != textKey(artist) {
			continue
		}
		delta := 5000
		if t.DurationMS > 0 && recording.Length > 0 {
			delta = max(t.DurationMS-recording.Length, recording.Length-t.DurationMS)
		}
		if delta > 5000 {
			continue
		}
		if !hasMatchingRelease(t, recording.Releases) {
			delta += 5001
		}
		if delta < best {
			best, match = delta, recording
		}
	}
	return match, nil
}

func (r musicBrainzRelease) matches(albumKey string) bool {
	return albumKey != "" && (textKey(r.Title) == albumKey || textKey(r.Group.Title) == albumKey)
}

func hasMatchingRelease(t track, releases []musicBrainzRelease) bool {
	for _, album := range t.Albums {
		key := textKey(album.Title)
		for _, release := range releases {
			if release.matches(key) {
				return true
			}
		}
	}
	return false
}

func bestGenre(genres []namedCount) string {
	var best namedCount
	for _, genre := range genres {
		if genre.Name != "" && (genre.Count > best.Count || (genre.Count == best.Count && genre.Name < best.Name)) {
			best = genre
		}
	}
	return best.Name
}

func trackIdentity(t track) (string, string) {
	for _, artist := range t.Artists {
		if name := strings.TrimSpace(artist.Name); name != "" {
			return strings.TrimSpace(t.Title), name
		}
	}
	return "", ""
}

func textKey(raw string) string {
	var key strings.Builder
	for _, r := range strings.ToLower(raw) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			key.WriteRune(r)
		}
	}
	return key.String()
}
