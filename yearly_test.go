package main

import (
	"slices"
	"testing"
	"time"
)

func TestYearlyLikesUsesAddDatesAndIncludesEmptyYears(t *testing.T) {
	parse := func(value string) time.Time {
		t.Helper()
		date, err := time.Parse(time.RFC3339, value)
		if err != nil {
			t.Fatal(err)
		}
		return date
	}
	library := librarySnapshot{
		saved: map[string]bool{"1": true, "2": true, "3": true, "4": true, "5": true},
		likedAt: map[string]time.Time{
			"1": parse("2022-12-31T21:00:00Z"),
			"2": parse("2023-12-31T20:59:59Z"),
			"3": parse("2024-12-31T21:00:00Z"),
			"4": parse("2025-01-06T10:12:31Z"),
			"6": parse("2026-01-01T10:00:00Z"),
		},
		tracks: []track{
			{ID: "1", Genre: "rock", Albums: []trackAlbum{{Year: 1991}}, Artists: []artist{{ID: "9", Name: "A"}}},
			{ID: "2", Genre: "rock", Artists: []artist{
				{ID: "9", Name: "A"},
				{ID: "9", Name: "A", Cover: artistCover{Type: "from-artist-photos", URI: "avatars.yandex.net/get-music-content/1/artist-a/%%"}},
			}},
			{ID: "3", Genre: "pop", Artists: []artist{{ID: "10", Name: "B", OGImage: "//avatars.mds.yandex.net/get-music-content/1/artist-b/%%"}}},
			{ID: "5", Genre: "electronic"},
		},
	}
	report := library.overview()
	if report.Undated != 1 || len(report.Years) != 3 || report.Years[0].Year != 2023 ||
		report.Years[0].Count != 2 || report.Years[1].Year != 2024 || report.Years[1].Count != 0 ||
		report.Years[2].Year != 2025 || report.Years[2].Count != 2 {
		t.Fatalf("unexpected years: %+v", report)
	}
	if !slices.Equal(report.Years[0].Artists, []namedCount{{"A", 2}}) ||
		!slices.Equal(report.Years[2].Genres, []namedCount{{unknownGenre, 1}, {"Поп", 1}}) {
		t.Fatalf("unexpected annual rankings: %+v", report.Years)
	}
	if report.Years[0].LeaderImageURL != "https://avatars.yandex.net/get-music-content/1/artist-a/200x200" ||
		report.Years[1].LeaderImageURL != "" ||
		report.Years[2].LeaderImageURL != "https://avatars.mds.yandex.net/get-music-content/1/artist-b/200x200" {
		t.Fatalf("unexpected leader portraits: %+v", report.Years)
	}
	if len(report.GenreTrends) != 2 || report.GenreTrends[0].Name != "Рок" ||
		!slices.Equal(report.GenreTrends[0].Counts, []int{2, 0, 0}) ||
		report.GenreTrends[1].Name != "Поп" || !slices.Equal(report.GenreTrends[1].Counts, []int{0, 0, 1}) {
		t.Fatalf("unexpected trends: %+v", report.GenreTrends)
	}
}

func TestGenreTrendsUsesTheFiveMostLikedGenresAcrossYears(t *testing.T) {
	years := []yearLikes{
		{Year: 2024, Genres: []namedCount{{"A", 2}, {"B", 4}, {"C", 5}, {"D", 3}, {unknownGenre, 100}}},
		{Year: 2025, Genres: []namedCount{{"A", 8}, {"E", 2}, {"F", 1}}},
	}
	trends := genreTrends(years)
	var got []string
	for _, genre := range trends {
		got = append(got, genre.Name)
	}
	if !slices.Equal(got, []string{"A", "C", "B", "D", "E"}) {
		t.Fatalf("unexpected trend selection: %v", got)
	}
}

func TestArtistPortraitUsesOnlyCatalogImages(t *testing.T) {
	for _, raw := range []string{"https://example.invalid/artist/%%", "http://avatars.yandex.net/a/%%", "https://other@avatars.yandex.net/a/%%", "https://avatars.yandex.net.evil.invalid/%%"} {
		if got := catalogArtistImage(raw); got != "" {
			t.Fatalf("unexpected image for %q: %q", raw, got)
		}
	}
	if photo := (artist{Cover: artistCover{Type: "from-album-cover", URI: "avatars.yandex.net/get-music-content/1/album/%%"}}).portraitURL(); photo != "" {
		t.Fatalf("album cover used as a portrait: %q", photo)
	}
}
