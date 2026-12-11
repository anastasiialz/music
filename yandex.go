package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var errUnauthorized = errors.New("Yandex authorization expired")

type yandex struct {
	http                                                   *http.Client
	oauthURL, musicURL, profileURL, clientID, clientSecret string
}

type deviceCode struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	Interval   int    `json:"interval"`
	ExpiresIn  int    `json:"expires_in"`
}

const (
	musicScope     = "music:read"
	nameScope      = "login:info"
	avatarScope    = "login:avatar"
	requestedScope = musicScope + " " + nameScope + " " + avatarScope
)

type tokenResponse struct {
	AccessToken string  `json:"access_token"`
	Error       string  `json:"error"`
	ExpiresIn   int     `json:"expires_in"`
	Scope       *string `json:"scope"`
}

func (y yandex) request(ctx context.Context, endpoint, token string, form url.Values, out any) error {
	method := http.MethodGet
	var body io.Reader
	if form != nil {
		method, body = http.MethodPost, strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.Header.Set("Authorization", "OAuth "+token)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "ru")
	resp, err := y.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return errUnauthorized
	}
	// OAuth returns expected device-flow states as JSON in HTTP 400 responses.
	_, oauthPoll := out.(*tokenResponse)
	if resp.StatusCode != http.StatusOK && !(oauthPoll && resp.StatusCode == http.StatusBadRequest) {
		return fmt.Errorf("Yandex returned HTTP %d", resp.StatusCode)
	}
	bodyLimit := &io.LimitedReader{R: resp.Body, N: (32 << 20) + 1}
	decoder := json.NewDecoder(bodyLimit)
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF || bodyLimit.N == 0 {
		return errors.New("invalid Yandex response body")
	}
	return nil
}

func (y yandex) start(ctx context.Context, scope, deviceName string) (deviceCode, error) {
	var code deviceCode
	err := y.request(ctx, y.oauthURL+"/device/code", "", url.Values{
		"client_id": {y.clientID}, "device_name": {deviceName}, "device_id": {randomID()},
		"scope": {scope},
	}, &code)
	if err == nil && (code.DeviceCode == "" || code.UserCode == "" || code.ExpiresIn < 1) {
		err = errors.New("invalid device code response")
	}
	return code, err
}

func (y yandex) poll(ctx context.Context, code string) (tokenResponse, error) {
	var response tokenResponse
	err := y.request(ctx, y.oauthURL+"/token", "", url.Values{
		"grant_type": {"device_code"}, "code": {code},
		"client_id": {y.clientID}, "client_secret": {y.clientSecret},
	}, &response)
	return response, err
}

// An omitted scope means Yandex granted the requested set. If it reports
// effective scopes explicitly, only the requested rights are accepted.
func (t tokenResponse) hasScopes(required string) bool {
	if t.Scope == nil {
		return true
	}
	expected := strings.Fields(required)
	scopes := make(map[string]bool)
	for _, scope := range strings.Fields(*t.Scope) {
		scopes[scope] = true
	}
	for _, scope := range expected {
		if !scopes[scope] {
			return false
		}
	}
	return len(scopes) == len(expected)
}

type listenerProfile struct {
	Name      string `json:"name,omitempty"`
	Login     string `json:"login,omitempty"`
	AvatarURL string `json:"avatarUrl,omitempty"`
}

func (y yandex) profile(ctx context.Context, token string) listenerProfile {
	var profile listenerProfile
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var account struct {
		DisplayName string `json:"display_name"`
		Login       string `json:"login"`
		FirstName   string `json:"first_name"`
		LastName    string `json:"last_name"`
		AvatarID    string `json:"default_avatar_id"`
		AvatarEmpty bool   `json:"is_avatar_empty"`
	}
	if err := y.request(ctx, y.profileURL+"/info?format=json", token, nil, &account); err != nil {
		return profile
	}
	profile.Login = strings.TrimSpace(account.Login)
	profile.Name = strings.TrimSpace(account.DisplayName)
	if profile.Name == "" {
		profile.Name = strings.TrimSpace(account.FirstName + " " + account.LastName)
	}
	if !account.AvatarEmpty && account.AvatarID != "" {
		profile.AvatarURL = "https://avatars.yandex.net/get-yapic/" + url.PathEscape(account.AvatarID) + "/islands-68"
	}
	return profile
}

type namedCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type libraryStats struct {
	Tracks         int          `json:"tracks"`
	ArtistCount    int          `json:"artistCount"`
	GenreCount     int          `json:"genreCount"`
	Genres         []namedCount `json:"genres"`
	Decades        []namedCount `json:"decades"`
	Artists        []namedCount `json:"artists"`
	MissingTracks  int          `json:"missingTracks"`
	leaderImageURL string
}

// The Music API serializes the same catalog identifier as a number or a string.
type catalogID string

func (id *catalogID) UnmarshalJSON(data []byte) error {
	if data[0] == '"' {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*id = catalogID(value)
		return nil
	}
	var value json.Number
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*id = catalogID(value)
	return nil
}

type artistCover struct {
	Type string `json:"type"`
	URI  string `json:"uri"`
}

type artist struct {
	ID      catalogID   `json:"id"`
	Name    string      `json:"name"`
	Genres  []string    `json:"genres"`
	Cover   artistCover `json:"cover"`
	OGImage string      `json:"ogImage"`
}

func (a artist) key(name string) string {
	if a.ID != "" && a.ID != "0" {
		return "id:" + string(a.ID)
	}
	return strings.ToLower(name)
}

func (a artist) portraitURL() string {
	if !strings.HasPrefix(a.Cover.Type, "from-album") {
		if picture := catalogImageURL(a.Cover.URI); picture != "" {
			return picture
		}
	}
	return catalogImageURL(a.OGImage)
}

func catalogImageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.ReplaceAll(raw, "%%", "200x200")
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	} else if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	image, err := url.Parse(raw)
	if err != nil || image.Scheme != "https" || image.User != nil || image.Path == "" {
		return ""
	}
	switch image.Host {
	case "avatars.yandex.net", "avatars.mds.yandex.net":
		return image.String()
	default:
		return ""
	}
}

type trackAlbum struct {
	ID          catalogID `json:"id,omitempty"`
	Title       string    `json:"title"`
	CoverURI    string    `json:"coverUri,omitempty"`
	Genre       string    `json:"genre"`
	Year        int       `json:"year"`
	ReleaseDate string    `json:"releaseDate"`
}

type track struct {
	Available  *bool        `json:"available,omitempty"`
	Title      string       `json:"title"`
	Version    string       `json:"version,omitempty"`
	CoverURI   string       `json:"coverUri,omitempty"`
	DurationMS int          `json:"durationMs"`
	ISRC       string       `json:"isrc,omitempty"`
	ID         catalogID    `json:"id"`
	Genre      string       `json:"genre"`
	Albums     []trackAlbum `json:"albums"`
	Artists    []artist     `json:"artists"`
	Source     string       `json:"trackSource,omitempty"`
}

func (t track) coverURL() string {
	if cover := catalogImageURL(t.CoverURI); cover != "" {
		return cover
	}
	for _, album := range t.Albums {
		if cover := catalogImageURL(album.CoverURI); cover != "" {
			return cover
		}
	}
	return ""
}

type librarySnapshot struct {
	accountUID     int64
	tracks         []track
	removedTracks  []track
	uploadedTracks []track
	failedCatalog  map[string]bool
	saved          map[string]bool
	likedAt        map[string]time.Time
	genreLabels    map[string]string
	stats          libraryStats
}

func (y yandex) accountUID(ctx context.Context, token string) (int64, error) {
	var account struct {
		Result struct {
			Account struct {
				UID int64 `json:"uid"`
			} `json:"account"`
		} `json:"result"`
	}
	if err := y.request(ctx, y.musicURL+"/account/status", token, nil, &account); err != nil {
		return 0, err
	}
	if account.Result.Account.UID <= 0 {
		return 0, errors.New("missing account ID in Yandex response")
	}
	return account.Result.Account.UID, nil
}

const catalogTrackBatchSize = 100

type yandexLikedTrack struct {
	ID        catalogID `json:"id"`
	AlbumID   catalogID `json:"albumId"`
	Timestamp string    `json:"timestamp"`
}

type yandexLikes struct {
	UID        int64              `json:"uid"`
	Count      *int               `json:"count"`
	TrackCount *int               `json:"trackCount"`
	HasMore    bool               `json:"hasMore"`
	NextCursor string             `json:"nextCursor"`
	Tracks     []yandexLikedTrack `json:"tracks"`
}

func (list *yandexLikes) validate(uid int64) error {
	if list == nil || list.Tracks == nil || (list.UID != 0 && list.UID != uid) || list.HasMore || list.NextCursor != "" {
		return errors.New("missing or incomplete Yandex likes list")
	}
	for _, count := range []*int{list.Count, list.TrackCount} {
		if count != nil && *count != len(list.Tracks) {
			return errors.New("Yandex likes count does not match track list")
		}
	}
	return nil
}

func (list *yandexLikes) snapshot(uid int64) (librarySnapshot, []string, error) {
	if err := list.validate(uid); err != nil {
		return librarySnapshot{}, nil, err
	}
	snapshot := librarySnapshot{accountUID: uid, saved: make(map[string]bool), likedAt: make(map[string]time.Time)}
	var ids []string
	for _, item := range list.Tracks {
		id := string(item.ID)
		if strings.TrimSpace(id) == "" {
			return librarySnapshot{}, nil, errors.New("missing track ID in Yandex likes list")
		}
		if added, err := time.Parse(time.RFC3339Nano, item.Timestamp); err == nil && added.After(snapshot.likedAt[id]) && time.Unix(0, added.UnixNano()).Equal(added) {
			snapshot.likedAt[id] = added.UTC()
		}
		if snapshot.saved[id] {
			continue
		}
		snapshot.saved[id] = true
		if item.AlbumID != "" {
			id += ":" + string(item.AlbumID)
		}
		ids = append(ids, id)
	}
	return snapshot, ids, nil
}

func (y yandex) library(ctx context.Context, token string, uid int64, previous map[string]time.Time) (librarySnapshot, error) {
	var likes struct {
		Result struct {
			Library *yandexLikes `json:"library"`
		} `json:"result"`
	}
	path := "/users/" + strconv.FormatInt(uid, 10) + "/likes/tracks"
	if err := y.request(ctx, y.musicURL+path, token, nil, &likes); err != nil {
		return librarySnapshot{}, err
	}
	snapshot, ids, err := likes.Result.Library.snapshot(uid)
	if err != nil {
		return librarySnapshot{}, err
	}
	public, uploads := splitTrackLookups(ids)
	removed, removedUploads := splitTrackLookups(removedTrackIDs(previous, snapshot.saved))
	snapshot.tracks, snapshot.failedCatalog = y.collectionMetadata(ctx, "", public)
	snapshot.removedTracks, _ = y.collectionMetadata(ctx, "", removed)
	// Authorized cards belong only to this account's collection archive.
	snapshot.uploadedTracks, _ = y.collectionMetadata(ctx, token, slices.Concat(uploads, removedUploads))
	if len(snapshot.tracks) > 0 {
		snapshot.genreLabels = y.genreLabels(ctx)
	}
	return snapshot, nil
}

var uploadTrackID = regexp.MustCompile(`^[[:xdigit:]]{8}(-[[:xdigit:]]{4}){3}-[[:xdigit:]]{12}$`)

func splitTrackLookups(ids []string) (public, uploads []string) {
	for _, id := range ids {
		base, _, _ := strings.Cut(id, ":")
		if uploadTrackID.MatchString(base) {
			uploads = append(uploads, base)
		} else {
			public = append(public, id)
		}
	}
	return public, uploads
}

func removedTrackIDs(previous map[string]time.Time, current map[string]bool) []string {
	var removed []string
	for id := range previous {
		if !current[id] {
			removed = append(removed, id)
		}
	}
	slices.Sort(removed)
	return removed
}

// Likes membership and catalog responses are independent. A failed batch
// supplies no cards, not evidence that its tracks are unavailable.
func (y yandex) collectionMetadata(ctx context.Context, token string, ids []string) ([]track, map[string]bool) {
	var tracks []track
	var failed map[string]bool
	for batch := range slices.Chunk(ids, catalogTrackBatchSize) {
		found, err := y.trackMetadataWithToken(ctx, token, batch)
		if err == nil {
			tracks = append(tracks, matchedTracks(batch, found)...)
			continue
		}
		if failed == nil {
			failed = make(map[string]bool)
		}
		for _, id := range batch {
			key, _, _ := strings.Cut(id, ":")
			failed[key] = true
		}
	}
	return tracks, failed
}

func matchedTracks(ids []string, tracks []track) []track {
	expected := make(map[catalogID]bool, len(ids))
	for _, id := range ids {
		key, _, _ := strings.Cut(id, ":")
		expected[catalogID(key)] = true
	}
	return slices.DeleteFunc(tracks, func(item track) bool {
		keep := expected[item.ID]
		delete(expected, item.ID)
		return !keep
	})
}

func (y yandex) trackMetadata(ctx context.Context, ids []string) ([]track, error) {
	return y.trackMetadataWithToken(ctx, "", ids)
}

func (y yandex) trackMetadataWithToken(ctx context.Context, token string, ids []string) ([]track, error) {
	var batch struct {
		Result *[]struct {
			track
			Error     string `json:"error"`
			UGCArtist string `json:"ugcArtistName"`
		} `json:"result"`
	}
	err := y.request(ctx, y.musicURL+"/tracks", token, url.Values{
		"track-ids":      {strings.Join(ids, ",")},
		"with-positions": {"false"},
	}, &batch)
	if err != nil {
		return nil, err
	}
	if batch.Result == nil {
		return nil, errors.New("missing tracks in Yandex response")
	}
	items := make([]track, 0, len(*batch.Result))
	for _, card := range *batch.Result {
		if card.Error != "" {
			continue
		}
		if token != "" {
			card.track.Artists = uploadArtists(card.track.Artists, card.UGCArtist)
		}
		items = append(items, card.track)
	}
	return items, nil
}

func uploadArtists(artists []artist, ugcArtist string) []artist {
	if slices.ContainsFunc(artists, func(credit artist) bool { return strings.TrimSpace(credit.Name) != "" }) {
		return artists
	}
	var credits []artist
	for name := range strings.SplitSeq(ugcArtist, ";") {
		if name = strings.TrimSpace(name); name != "" {
			credits = append(credits, artist{Name: name})
		}
	}
	return credits
}

type catalogGenre struct {
	ID        string         `json:"id"`
	Title     string         `json:"title"`
	Subgenres []catalogGenre `json:"subGenres"`
}

func (g catalogGenre) addLabels(labels map[string]string) {
	if g.ID != "" && g.Title != "" {
		labels[g.ID] = g.Title
	}
	for _, child := range g.Subgenres {
		child.addLabels(labels)
	}
}

func (y yandex) genreLabels(ctx context.Context) map[string]string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var catalog struct {
		Result []catalogGenre `json:"result"`
	}
	if err := y.request(ctx, y.musicURL+"/genres", "", nil, &catalog); err != nil {
		return nil
	}
	labels := make(map[string]string)
	for _, genre := range catalog.Result {
		genre.addLabels(labels)
	}
	return labels
}

const (
	unknownGenre  = "Без жанра"
	artistTopSize = 10
)

type artistTally struct {
	namedCount
	key, imageURL string
}

func summarize(tracks []track, saved map[string]bool, labels map[string]string) libraryStats {
	stats := libraryStats{Tracks: len(saved), Genres: []namedCount{}, Artists: []namedCount{}}
	genreCounts := make(map[string]int)
	decadeCounts := make(map[int]int)
	artistCounts := make(map[string]artistTally)
	processed := make(map[string]bool)
	for _, t := range tracks {
		if !saved[string(t.ID)] || processed[string(t.ID)] {
			continue
		}
		processed[string(t.ID)] = true
		genreCounts[trackGenre(t, labels)]++
		decadeCounts[trackReleaseYear(t)/10*10]++
		credited := make(map[string]bool)
		for _, a := range t.Artists {
			name := strings.TrimSpace(a.Name)
			if name == "" {
				continue
			}
			key := a.key(name)
			row := artistCounts[key]
			if row.imageURL == "" {
				row.imageURL = a.portraitURL()
			}
			if !credited[key] {
				credited[key] = true
				row.key, row.Name = key, name
				row.Count++
			}
			artistCounts[key] = row
		}
	}

	stats.MissingTracks = stats.Tracks - len(processed)
	if stats.MissingTracks > 0 {
		genreCounts[unknownGenre] += stats.MissingTracks
		decadeCounts[0] += stats.MissingTracks
	}
	stats.Decades = decadeRows(decadeCounts)
	for genre, count := range genreCounts {
		stats.Genres = append(stats.Genres, namedCount{genre, count})
		if genre != unknownGenre {
			stats.GenreCount++
		}
	}
	stats.ArtistCount = len(artistCounts)
	ranked := make([]artistTally, 0, len(artistCounts))
	for _, row := range artistCounts {
		ranked = append(ranked, row)
	}
	sort.Slice(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.namedCount == b.namedCount {
			return a.key < b.key
		}
		return countOrder(a.namedCount, b.namedCount)
	})
	for _, row := range ranked[:min(artistTopSize, len(ranked))] {
		stats.Artists = append(stats.Artists, row.namedCount)
	}
	if len(ranked) > 0 {
		stats.leaderImageURL = ranked[0].imageURL
	}
	sort.Slice(stats.Genres, func(i, j int) bool { return countOrder(stats.Genres[i], stats.Genres[j]) })
	return stats
}

func countOrder(a, b namedCount) bool {
	if a.Count != b.Count {
		return a.Count > b.Count
	}
	return a.Name < b.Name
}

func trackGenre(t track, labels map[string]string) string {
	if genre := normalizedGenre(t.Genre, labels); genre != "" {
		return genre
	}
	for _, album := range t.Albums {
		if genre := normalizedGenre(album.Genre, labels); genre != "" {
			return genre
		}
	}
	for _, a := range t.Artists {
		for _, tag := range a.Genres {
			if genre := normalizedGenre(tag, labels); genre != "" {
				return genre
			}
		}
	}
	return unknownGenre
}

func normalizedGenre(raw string, labels map[string]string) string {
	tag := strings.ToLower(strings.TrimSpace(raw))
	if title := labels[tag]; title != "" {
		return title
	}
	switch tag {
	case "":
		return ""
	case "pop":
		return "Поп"
	case "rock":
		return "Рок"
	case "rap", "hip-hop", "hiphop":
		return "Хип-хоп"
	case "edmgenre":
		return "Танцевальная электроника"
	case "electronic", "electronics":
		return "Электроника"
	case "indie":
		return "Инди"
	case "alternative":
		return "Альтернатива"
	case "jazz":
		return "Джаз"
	case "classical":
		return "Классика"
	case "metal":
		return "Метал"
	case "rusrap":
		return "Русский рэп"
	case "rusrock":
		return "Русский рок"
	case "ruspop":
		return "Русская поп-музыка"
	default:
		label := strings.NewReplacer("-", " ", "_", " ").Replace(tag)
		first, size := utf8.DecodeRuneInString(label)
		return string(unicode.ToUpper(first)) + label[size:]
	}
}
