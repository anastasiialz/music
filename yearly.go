package main

import "sort"

const trendGenreLimit = 5

type yearLikes struct {
	Year           int          `json:"year"`
	Count          int          `json:"count"`
	Artists        []namedCount `json:"artists"`
	Genres         []namedCount `json:"genres"`
	LeaderImageURL string       `json:"leaderImageUrl,omitempty"`
}

type genreTrend struct {
	Name   string `json:"name"`
	Counts []int  `json:"counts"`
}

func (s librarySnapshot) yearlyLikes(first, last int, savedByYear map[int]map[string]bool) []yearLikes {
	tracksByYear := make(map[int][]track)
	for _, entry := range s.tracks {
		added, ok := s.likedAt[string(entry.ID)]
		if !ok {
			continue
		}
		year := added.In(timelineLocation).Year()
		tracksByYear[year] = append(tracksByYear[year], entry)
	}
	result := make([]yearLikes, 0, last-first+1)
	for year := first; year <= last; year++ {
		stats := summarize(tracksByYear[year], savedByYear[year], s.genreLabels)
		result = append(result, yearLikes{Year: year, Count: stats.Tracks, Artists: stats.Artists, Genres: stats.Genres, LeaderImageURL: stats.leaderImageURL})
	}
	return result
}

func genreTrends(years []yearLikes) []genreTrend {
	counts := make(map[string][]int)
	totals := make(map[string]int)
	for index, year := range years {
		for _, genre := range year.Genres {
			if genre.Name == unknownGenre {
				continue
			}
			if counts[genre.Name] == nil {
				counts[genre.Name] = make([]int, len(years))
			}
			counts[genre.Name][index] = genre.Count
			totals[genre.Name] += genre.Count
		}
	}
	names := make([]namedCount, 0, len(counts))
	for name, total := range totals {
		names = append(names, namedCount{name, total})
	}
	sort.Slice(names, func(i, j int) bool { return countOrder(names[i], names[j]) })

	result := make([]genreTrend, 0, min(trendGenreLimit, len(names)))
	for _, genre := range names[:min(trendGenreLimit, len(names))] {
		result = append(result, genreTrend{Name: genre.Name, Counts: counts[genre.Name]})
	}
	return result
}
