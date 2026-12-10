package main

import (
	"sort"
	"strconv"
	"strings"
)

func trackReleaseYear(t track) int {
	earliest := 0
	for _, album := range t.Albums {
		year := album.Year
		if year < 10 || year > 9999 {
			date := strings.TrimSpace(album.ReleaseDate)
			if len(date) < 4 || (len(date) > 4 && date[4] != '-') {
				continue
			}
			year, _ = strconv.Atoi(date[:4])
		}
		if year >= 10 && year <= 9999 && (earliest == 0 || year < earliest) {
			earliest = year
		}
	}
	return earliest
}

func decadeRows(counts map[int]int) []namedCount {
	decades := make([]int, 0, len(counts))
	for decade := range counts {
		if decade != 0 {
			decades = append(decades, decade)
		}
	}
	sort.Ints(decades)
	rows := make([]namedCount, 0, len(counts))
	for _, decade := range decades {
		rows = append(rows, namedCount{strconv.Itoa(decade) + "-е", counts[decade]})
	}
	if unknown := counts[0]; unknown > 0 {
		rows = append(rows, namedCount{"Без года", unknown})
	}
	return rows
}
