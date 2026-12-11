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
	"strconv"
	"strings"
	"time"
)

const wikipediaLicense = "https://creativecommons.org/licenses/by-sa/4.0/"

var (
	wikidataEntityID = regexp.MustCompile("^Q[1-9][0-9]*$")
	wikipediaSection = regexp.MustCompile(`(?m)^={1,6}[ \t]*(.+?)[ \t]*={1,6}[ \t]*$`)
	wikidataTime     = regexp.MustCompile("^[+]([0-9]{4})-([0-9]{2})-([0-9]{2})T")
)

type wikiArticle struct {
	language string
	title    string
}

type wikidataStatement struct {
	Rank     string
	Mainsnak struct {
		DataValue struct{ Value json.RawMessage }
	}
}

type wikidataReference struct {
	Sitelinks map[string]struct{ Title string }
	Claims    map[string][]wikidataStatement
}

func (entity referenceEntity) wikidataID() string {
	var id string
	for _, relation := range entity.Relations {
		candidate := relation.wikidataID()
		if candidate == "" {
			continue
		}
		if id != "" && id != candidate {
			return ""
		}
		id = candidate
	}
	return id
}

func (relation referenceRelation) wikidataID() string {
	link, err := url.Parse(relation.URL.Resource)
	if relation.Type != "wikidata" || err != nil || link.User != nil {
		return ""
	}
	if link.Host != "www.wikidata.org" && link.Host != "wikidata.org" {
		return ""
	}
	id := strings.TrimPrefix(link.Path, "/wiki/")
	if !wikidataEntityID.MatchString(id) {
		return ""
	}
	return id
}

func (entity referenceEntity) wikipediaArticles() []wikiArticle {
	var articles []wikiArticle
	for _, language := range []string{"ru", "en"} {
		for _, relation := range entity.Relations {
			link, err := url.Parse(relation.URL.Resource)
			if err == nil && relation.Type == "wikipedia" && link.Host == language+".wikipedia.org" &&
				link.User == nil && strings.HasPrefix(link.Path, "/wiki/") {
				articles = append(articles, wikiArticle{language: language, title: strings.TrimPrefix(link.Path, "/wiki/")})
			}
		}
	}
	return articles
}

func (entity referenceEntity) workWikidataID() string {
	var found string
	for _, relation := range entity.Relations {
		if relation.Type != "performance" || relation.Work == nil {
			continue
		}
		id := relation.Work.wikidataID()
		if id == "" || (found != "" && found != id) {
			return ""
		}
		found = id
	}
	return found
}

func (s *musicBrainzClient) wikimedia(ctx context.Context, host string, params url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	params.Set("format", "json")
	params.Set("maxlag", "5")
	endpoint := "https://" + host + "/w/api.php?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "MyMusicLibrary/1.1 (https://github.com/anastasiialz/music)")
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Wikimedia HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

func (s *musicBrainzClient) wikidataReference(ctx context.Context, id string) (wikidataReference, error) {
	var response struct {
		Entities map[string]wikidataReference
		Error    *struct{ Code string }
	}
	err := s.wikimedia(ctx, "www.wikidata.org", url.Values{
		"action": {"wbgetentities"}, "ids": {id}, "props": {"claims|sitelinks"}, "sitefilter": {"ruwiki|enwiki"},
	}, &response)
	if response.Error != nil {
		err = fmt.Errorf("Wikidata API: %s", response.Error.Code)
	}
	return response.Entities[id], referenceSourceError(referenceWikidata, err)
}

func (entity wikidataReference) articles() []wikiArticle {
	var articles []wikiArticle
	for _, language := range []string{"ru", "en"} {
		if link := entity.Sitelinks[language+"wiki"]; link.Title != "" {
			articles = append(articles, wikiArticle{language: language, title: link.Title})
		}
	}
	return articles
}

func (entity wikidataReference) performedBy(expected []string) bool {
	performers := entity.Claims["P175"]
	if len(expected) == 0 || len(expected) != len(performers) {
		return false
	}
	found := make(map[string]bool, len(performers))
	for _, statement := range performers {
		var value struct{ ID string }
		if json.Unmarshal(statement.Mainsnak.DataValue.Value, &value) == nil && statement.Rank != "deprecated" {
			found[value.ID] = true
		}
	}
	for _, id := range expected {
		if id == "" || !found[id] {
			return false
		}
		delete(found, id)
	}
	return true
}

func (entity wikidataReference) date(property string) string {
	var found string
	for _, statement := range entity.Claims[property] {
		date := statement.date()
		if date == "" {
			continue
		}
		if found != "" && found != date {
			return ""
		}
		found = date
	}
	return found
}

func (statement wikidataStatement) date() string {
	if statement.Rank == "deprecated" {
		return ""
	}
	var value struct {
		Time      string
		Precision int
	}
	if json.Unmarshal(statement.Mainsnak.DataValue.Value, &value) != nil || value.Precision < 9 {
		return ""
	}
	parts := wikidataTime.FindStringSubmatch(value.Time)
	if parts == nil {
		return ""
	}
	return strings.Join(parts[1:min(4, value.Precision-7)], "-")
}

func (s *musicBrainzClient) referenceWithSources(ctx context.Context, kind, name, path string, entity referenceEntity, performers []string) (referenceEntry, error) {
	entry := referenceEntry{Kind: kind, Name: name, Sources: []referenceSource{entity.musicBrainzSource(path)}}
	sources, err := s.referenceWikiSources(ctx, entity.wikidataID(), entity.wikipediaArticles(), kind)
	if kind == "track" && !slices.ContainsFunc(sources, func(source referenceSource) bool { return source.Language != "" }) {
		work, workErr := s.referenceWorkSources(ctx, entity.workWikidataID(), performers)
		sources = append(work, sources...)
		err = errors.Join(err, workErr)
	}
	entry.Sources = append(sources, entry.Sources...)
	return entry, err
}

func (s *musicBrainzClient) referenceWikiSources(ctx context.Context, id string, articles []wikiArticle, kind string) ([]referenceSource, error) {
	if id == "" {
		return s.wikipediaSources(ctx, articles, "", kind)
	}
	entity, err := s.wikidataReference(ctx, id)
	if err != nil {
		sources, articleErr := s.wikipediaSources(ctx, articles, id, kind)
		return sources, errors.Join(err, articleErr)
	}
	articles = append(entity.articles(), articles...)
	slices.SortStableFunc(articles, func(a, b wikiArticle) int { return strings.Compare(b.language, a.language) })
	sources, articleErr := s.wikipediaSources(ctx, articles, id, kind)
	item := referenceSource{Name: "Wikidata", URL: "https://www.wikidata.org/wiki/" + id}
	switch kind {
	case "track", "album":
		item.addFact("Дата выпуска", entity.date("P577"))
	case "artist":
		item.addFact("Основание", entity.date("P571"))
	}
	return append(sources, item), articleErr
}

func (s *musicBrainzClient) referenceWorkSources(ctx context.Context, id string, performers []string) ([]referenceSource, error) {
	if id == "" || len(performers) == 0 || slices.Contains(performers, "") {
		return nil, nil
	}
	work, err := s.wikidataReference(ctx, id)
	if err != nil || !work.performedBy(performers) {
		return nil, err
	}
	sources, err := s.wikipediaSources(ctx, work.articles(), id, "track")
	if len(sources) > 0 {
		sources[0].Name = "Википедия о песне"
	}
	return sources, err
}

type wikipediaPage struct {
	Title     string
	Extract   string
	LastRevID int64 `json:"lastrevid"`
	Missing   bool
	PageProps map[string]string
}

func (s *musicBrainzClient) wikipediaSources(ctx context.Context, articles []wikiArticle, id, kind string) ([]referenceSource, error) {
	var lookupErr error
	seen := make(map[wikiArticle]bool, len(articles))
	for _, article := range articles {
		article.title = strings.ReplaceAll(strings.TrimSpace(article.title), "_", " ")
		if seen[article] {
			continue
		}
		seen[article] = true
		source, err := s.wikipediaSource(ctx, article, id, kind)
		lookupErr = errors.Join(lookupErr, err)
		if source.URL != "" {
			return []referenceSource{source}, nil
		}
	}
	return nil, referenceSourceError(referenceWikipedia, lookupErr)
}

func (s *musicBrainzClient) wikipediaSource(ctx context.Context, article wikiArticle, id, kind string) (referenceSource, error) {
	host := article.language + ".wikipedia.org"
	var response struct {
		Query struct{ Pages []wikipediaPage }
		Error *struct{ Code string }
	}
	err := s.wikimedia(ctx, host, url.Values{
		"action": {"query"}, "prop": {"extracts|pageprops|info"}, "titles": {article.title},
		"formatversion": {"2"}, "redirects": {"1"}, "explaintext": {"1"}, "exsectionformat": {"wiki"},
		"ppprop": {"wikibase_item|disambiguation"},
	}, &response)
	if response.Error != nil {
		return referenceSource{}, fmt.Errorf("Wikipedia API: %s", response.Error.Code)
	}
	if err != nil || len(response.Query.Pages) != 1 {
		return referenceSource{}, err
	}
	page := response.Query.Pages[0]
	if !page.matches(id) {
		return referenceSource{}, nil
	}
	return page.referenceSource(host, article.language, kind), nil
}

func (page wikipediaPage) matches(id string) bool {
	_, disambiguation := page.PageProps["disambiguation"]
	return !page.Missing && !disambiguation && page.Title != "" && (id == "" || page.PageProps["wikibase_item"] == id)
}

func (page wikipediaPage) referenceSource(host, language, kind string) referenceSource {
	link := url.URL{Scheme: "https", Host: host, Path: "/wiki/" + strings.ReplaceAll(page.Title, " ", "_")}
	if page.LastRevID > 0 {
		link.RawQuery = url.Values{"oldid": {strconv.FormatInt(page.LastRevID, 10)}}.Encode()
	}
	sections := strings.Split(wikipediaSection.ReplaceAllString(page.Extract, "\x00$1"), "\x00")
	source := referenceSource{Name: "Википедия", URL: link.String(), Language: language, Text: referenceExcerpt(sections[0])}
	for _, section := range sections[1:] {
		title, body, _ := strings.Cut(section, "\n")
		if historyHeading(kind, title) {
			source.History = referenceExcerpt(body)
			if source.History != "" {
				link.Fragment = strings.ReplaceAll(strings.TrimSpace(title), " ", "_")
				source.HistoryURL = link.String()
				break
			}
		}
	}
	if source.Text != "" || source.History != "" {
		source.LicenseURL = wikipediaLicense
	}
	return source
}

func historyHeading(kind, title string) bool {
	heading := textKey(title)
	switch kind {
	case "artist":
		return slices.Contains([]string{"history", "career", "formation", "earlylife", "biography",
			"история", "биография", "образованиегруппы", "ранниегоды", "карьера"}, heading)
	case "track", "album":
		return slices.Contains([]string{"background", "recording", "backgroundandrecording", "backgroundandrelease",
			"writing", "writingandproduction", "release", "releasehistory", "history", "composition",
			"предыстория", "создание", "историясоздания", "запись", "выпуск", "история"}, heading)
	default:
		return false
	}
}

func referenceExcerpt(raw string) string {
	text := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	const limit = 360
	chars := []rune(text)
	if len(chars) <= limit {
		return text
	}
	short := string(chars[:limit])
	if end := strings.LastIndexByte(short, ' '); end > 0 {
		short = short[:end]
	}
	return short + "…"
}
