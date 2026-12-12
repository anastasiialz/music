package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	musicBrainzID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
	isrcPattern   = regexp.MustCompile("^[A-Z]{2}[A-Z0-9]{3}[0-9]{7}$")
)

const referenceMusicBrainzTimeout = 12 * time.Second

type referenceCredit struct {
	Name   string          `json:"name"`
	Artist referenceEntity `json:"artist"`
}

type referenceRelease struct {
	Date  string          `json:"date"`
	Title string          `json:"title"`
	Group referenceEntity `json:"release-group"`
}

type referenceRecording struct {
	ID             string                `json:"id"`
	ISRCs          []struct{ ID string } `json:"isrcs"`
	Title          string                `json:"title"`
	Length         int                   `json:"length"`
	FirstRelease   string                `json:"first-release-date"`
	Disambiguation string                `json:"disambiguation"`
	Credits        []referenceCredit     `json:"artist-credit"`
	Releases       []referenceRelease    `json:"releases"`
}

type referenceRecordingResults struct {
	Count      int
	Recordings []referenceRecording
}

type referenceEntity struct {
	ID           string                `json:"id"`
	Name         string                `json:"name"`
	Title        string                `json:"title"`
	FirstRelease string                `json:"first-release-date"`
	Area         struct{ Name string } `json:"area"`
	Releases     []referenceRelease    `json:"releases"`
	Relations    []referenceRelation   `json:"relations"`
	Credits      []referenceCredit     `json:"artist-credit"`
}

type referenceRelation struct {
	Type string
	URL  struct{ Resource string }
	Work *referenceEntity
}

func referenceTerm(field, value string) string {
	escaped := strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(value)
	return field + ":\"" + escaped + "\""
}

func (s *musicBrainzClient) findReferenceRecording(ctx context.Context, input referenceInput) (referenceRecording, error) {
	query := referenceTerm("recording", input.Title) + " AND " + referenceTerm("artist", input.Artists[0])
	isrc := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(input.ISRC))
	if isrcPattern.MatchString(isrc) {
		query = "(" + query + ") OR " + referenceTerm("isrc", isrc)
	} else {
		isrc = ""
	}
	response, err := s.searchReferenceRecordings(ctx, url.Values{
		"query": {query}, "limit": {"100"}, "fmt": {"json"},
	})
	if err != nil || response.Count > len(response.Recordings) {
		return referenceRecording{}, err
	}
	return selectReferenceRecording(response.Recordings, input, isrc), nil
}

func (s *musicBrainzClient) searchReferenceRecordings(ctx context.Context, query url.Values) (referenceRecordingResults, error) {
	const path = "/recording"
	var response referenceRecordingResults
	err := s.getReferenceMusicBrainz(ctx, path, query, &response)
	if err == nil || ctx.Err() != nil || s.musicBrainzURL != musicBrainzDefaultURL || !canTryMusicBrainzBeta(err) {
		return response, err
	}
	// Keep the same pacer and Retry-After when moving to the beta search.
	ctx, cancel := context.WithTimeout(ctx, referenceMusicBrainzTimeout)
	defer cancel()
	var beta referenceRecordingResults
	betaErr := s.getWithAttempts(ctx, "https://beta.musicbrainz.org/ws/2"+path, query, &beta, 1)
	return beta, referenceSourceError(referenceMusicBrainz, betaErr)
}

func canTryMusicBrainzBeta(err error) bool {
	var status musicBrainzHTTPError
	return !errors.As(err, &status) || status == http.StatusTooManyRequests || status >= 500
}

func selectReferenceRecording(candidates []referenceRecording, input referenceInput, isrc string) referenceRecording {
	var match referenceRecording
	best, ambiguous := noRecordingMatch, false
	for _, candidate := range candidates {
		if !musicBrainzID.MatchString(candidate.ID) {
			continue
		}
		quality := candidate.matchQuality(input, isrc)
		if quality == noRecordingMatch {
			continue
		}
		if quality > best {
			match, best, ambiguous = candidate, quality, false
		} else if quality == best && match.ID != candidate.ID {
			ambiguous = true
		}
	}
	if ambiguous {
		return referenceRecording{}
	}
	return match
}

const (
	noRecordingMatch = iota
	matchByDuration
	matchByAlbum
	matchByISRC
)

func (recording referenceRecording) matchQuality(input referenceInput, isrc string) int {
	if !sameReferenceCredits(recording.Credits, input.Artists) {
		return noRecordingMatch
	}
	if recording.matchesISRC(input, isrc) {
		return matchByISRC
	}
	if !sameReferenceTitle(recording, input) {
		return noRecordingMatch
	}
	knownDuration := input.Duration > 0 && recording.Length > 0
	if knownDuration && max(input.Duration-recording.Length, recording.Length-input.Duration) > 3000 {
		return noRecordingMatch
	}
	if referenceAlbumID(recording.Releases, input) != "" {
		return matchByAlbum
	}
	if knownDuration {
		return matchByDuration
	}
	return noRecordingMatch
}

func (recording referenceRecording) matchesISRC(input referenceInput, isrc string) bool {
	return isrc != "" && (textKey(recording.Title) == textKey(input.Title) || sameReferenceTitle(recording, input)) &&
		slices.ContainsFunc(recording.ISRCs, func(candidate struct{ ID string }) bool { return candidate.ID == isrc })
}

func sameReferenceTitle(recording referenceRecording, input referenceInput) bool {
	title, candidate, version := textKey(input.Title), textKey(recording.Title), textKey(input.Version)
	if version == "" {
		return title != "" && title == candidate
	}
	return candidate == title+version || (candidate == title && textKey(recording.Disambiguation) == version)
}

func sameReferenceCredits(credits []referenceCredit, artists []string) bool {
	if len(credits) != len(artists) {
		return false
	}
	for i, name := range artists {
		expected := textKey(name)
		if expected == "" || (expected != textKey(credits[i].Name) && expected != textKey(credits[i].Artist.Name)) {
			return false
		}
	}
	return true
}

func referenceAlbumID(releases []referenceRelease, input referenceInput) string {
	var id string
	for _, release := range releases {
		if !release.matchesReferenceAlbum(input) {
			continue
		}
		if id != "" && id != release.Group.ID {
			return ""
		}
		id = release.Group.ID
	}
	return id
}

func (release referenceRelease) matchesReferenceAlbum(input referenceInput) bool {
	name := release.Group.Title
	if name == "" {
		name = release.Title
	}
	if !musicBrainzID.MatchString(release.Group.ID) || input.Year <= 0 || textKey(name) != textKey(input.Album) {
		return false
	}
	date := release.Date
	if date == "" {
		date = release.Group.FirstRelease
	}
	return strings.SplitN(date, "-", 2)[0] == strconv.Itoa(input.Year)
}

func (s *musicBrainzClient) referenceEntity(ctx context.Context, path string, include string) (referenceEntity, error) {
	var entity referenceEntity
	err := s.getReferenceMusicBrainz(ctx, path, url.Values{"inc": {include}, "fmt": {"json"}}, &entity)
	return entity, err
}

func (s *musicBrainzClient) getReferenceMusicBrainz(ctx context.Context, path string, query url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, referenceMusicBrainzTimeout)
	defer cancel()
	return referenceSourceError(referenceMusicBrainz, s.get(ctx, s.musicBrainzURL+path, query, out))
}

func (s *musicBrainzClient) trackReference(ctx context.Context, input referenceInput) (trackReference, error) {
	match, err := s.findReferenceRecording(ctx, input)
	if err != nil {
		return trackReference{}, err
	}
	if match.ID == "" {
		return s.referenceThroughAlbum(ctx, input)
	}
	path := "/recording/" + match.ID
	recording, fetchErr := s.referenceEntity(ctx, path, "url-rels+work-rels+work-level-rels+releases+release-groups")
	if recording.FirstRelease == "" {
		recording.FirstRelease = match.FirstRelease
	}
	credits, performers, artistErr := s.referenceArtists(ctx, input.Artists, match.Credits)
	entry, trackErr := s.referenceWithSources(ctx, "track", input.Title, path, recording, performers)
	result := trackReference{Entries: append([]referenceEntry{entry}, credits...)}
	releases := append(match.Releases, recording.Releases...)
	albumID := referenceAlbumID(releases, input)
	if albumID == "" {
		return result, errors.Join(fetchErr, artistErr, trackErr)
	}
	album, albumErr := s.referenceAlbum(ctx, input.Album, albumID)
	if album.Kind != "" {
		result.Entries = append(result.Entries, album)
	}
	return result, errors.Join(fetchErr, artistErr, trackErr, albumErr)
}

func (s *musicBrainzClient) referenceThroughAlbum(ctx context.Context, input referenceInput) (trackReference, error) {
	if input.Album == "" || input.Year <= 0 {
		return trackReference{}, nil
	}
	year := strconv.Itoa(input.Year)
	query := referenceTerm("releasegroup", input.Album) + " AND " + referenceTerm("artist", input.Artists[0]) +
		" AND (firstreleasedate:" + year + " OR firstreleasedate:[" + year + "-01-01 TO " + year + "-12-31])"
	var response struct {
		Count  int
		Groups []referenceEntity `json:"release-groups"`
	}
	err := s.getReferenceMusicBrainz(ctx, "/release-group", url.Values{"query": {query}, "limit": {"2"}, "fmt": {"json"}}, &response)
	if err != nil || response.Count != 1 || len(response.Groups) != 1 {
		return trackReference{}, err
	}
	group := response.Groups[0]
	if !group.matchesReferenceGroup(input, year) {
		return trackReference{}, nil
	}
	album, err := s.referenceAlbum(ctx, input.Album, group.ID)
	if album.Kind == "" {
		return trackReference{}, err
	}
	artists, _, artistErr := s.referenceArtists(ctx, input.Artists, group.Credits)
	return trackReference{Entries: append(artists, album)}, errors.Join(err, artistErr)
}

func (entity referenceEntity) matchesReferenceGroup(input referenceInput, year string) bool {
	return musicBrainzID.MatchString(entity.ID) && textKey(entity.Title) == textKey(input.Album) &&
		strings.SplitN(entity.FirstRelease, "-", 2)[0] == year && sameReferenceCredits(entity.Credits, input.Artists)
}

func (s *musicBrainzClient) referenceArtists(ctx context.Context, names []string, credits []referenceCredit) ([]referenceEntry, []string, error) {
	var entries []referenceEntry
	var performers []string
	var lookupErr error
	for i, credit := range credits {
		if !musicBrainzID.MatchString(credit.Artist.ID) {
			continue
		}
		path := "/artist/" + credit.Artist.ID
		entity, fetchErr := s.referenceEntity(ctx, path, "url-rels")
		entry, sourcesErr := s.referenceWithSources(ctx, "artist", names[i], path, entity, nil)
		entries = append(entries, entry)
		performers = append(performers, entity.wikidataID())
		lookupErr = errors.Join(lookupErr, fetchErr, sourcesErr)
	}
	return entries, performers, lookupErr
}

func (s *musicBrainzClient) referenceAlbum(ctx context.Context, name, id string) (referenceEntry, error) {
	path := "/release-group/" + id
	entity, err := s.referenceEntity(ctx, path, "url-rels")
	if err != nil || textKey(entity.Title) != textKey(name) {
		return referenceEntry{}, err
	}
	return s.referenceWithSources(ctx, "album", name, path, entity, nil)
}

func (entity referenceEntity) musicBrainzSource(path string) referenceSource {
	source := referenceSource{Name: "MusicBrainz", URL: "https://musicbrainz.org" + path}
	source.addFact("Первый выпуск", entity.FirstRelease)
	source.addFact("Регион", entity.Area.Name)
	return source
}

func (source *referenceSource) addFact(label, value string) {
	if value = strings.TrimSpace(value); value != "" {
		source.Facts = append(source.Facts, label+" — "+value)
	}
}
