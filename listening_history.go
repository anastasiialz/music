package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

type listeningWindow struct {
	records   []listeningRecord
	oldestDay string
}

type historyItemID struct {
	ID      catalogID `json:"id,omitempty"`
	TrackID catalogID `json:"trackId,omitempty"`
	AlbumID catalogID `json:"albumId,omitempty"`
	UID     catalogID `json:"uid,omitempty"`
	Kind    catalogID `json:"kind,omitempty"`
	Seeds   []string  `json:"seeds,omitempty"`
}

type historyItem struct {
	Type string `json:"type"`
	Data struct {
		ID historyItemID `json:"itemId"`
	} `json:"data"`
}

// GET /music-history returns the grouped window in one response. The
// fullModelsCount parameter controls metadata, not the number of entries.
func (y yandex) listeningHistory(ctx context.Context, token string) (listeningWindow, error) {
	var response struct {
		Result struct {
			Tabs []struct {
				Date  string `json:"date"`
				Items []struct {
					Context historyItem   `json:"context"`
					Tracks  []historyItem `json:"tracks"`
				} `json:"items"`
			} `json:"historyTabs"`
		} `json:"result"`
	}
	if err := y.request(ctx, y.musicURL+"/music-history?fullModelsCount=0", token, nil, &response); err != nil {
		return listeningWindow{}, err
	}
	if response.Result.Tabs == nil {
		return listeningWindow{}, errors.New("missing historyTabs in Yandex listening history")
	}
	var window listeningWindow
	occurrences := make(map[string]int)
	for _, tab := range response.Result.Tabs {
		if _, err := time.Parse(time.DateOnly, tab.Date); err != nil {
			return listeningWindow{}, errors.New("invalid date in Yandex listening history")
		}
		if window.oldestDay == "" || tab.Date < window.oldestDay {
			window.oldestDay = tab.Date
		}
		for _, group := range tab.Items {
			source := strings.TrimSpace(group.Context.Type)
			contextID, err := json.Marshal(group.Context.Data.ID)
			if err != nil {
				return listeningWindow{}, err
			}
			for _, item := range group.Tracks {
				if item.Type != "" && item.Type != "track" {
					continue // Do not treat other media as tracks.
				}
				trackID := strings.TrimSpace(string(item.Data.ID.TrackID))
				if trackID == "" {
					return listeningWindow{}, errors.New("missing trackId in Yandex listening history")
				}
				// No event ID or timestamp. Keep the maximum visible count for
				// each day/track/context without relying on position in the window.
				identity, err := json.Marshal([4]string{tab.Date, trackID, source, string(contextID)})
				if err != nil {
					return listeningWindow{}, err
				}
				key := string(identity)
				occurrences[key]++
				window.records = append(window.records, listeningRecord{
					key: key + ":" + strconv.Itoa(occurrences[key]), trackID: trackID, playedOn: tab.Date, source: source,
				})
			}
		}
	}
	return window, nil
}
