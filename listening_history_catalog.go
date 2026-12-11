package main

import (
	"context"
	"sync"
	"time"
)

const historyCatalogTTL = 24 * time.Hour

// These are public catalog fields. Account history remains in the library store.
type historyCatalog struct {
	mu           sync.Mutex
	tracks       map[string]track
	tracksExpiry time.Time
	labels       map[string]string
	labelsExpiry time.Time
	aiCredits    map[string]string
	aiExpiry     time.Time
	aiRequests   chan struct{}
}

func (a *app) historyTrackMetadata(ctx context.Context, ids []string) map[string]track {
	catalog := &a.historyCatalog
	metadata := make(map[string]track, len(ids))
	missing := make([]string, 0, len(ids))
	catalog.mu.Lock()
	if !time.Now().Before(catalog.tracksExpiry) {
		catalog.tracks = make(map[string]track)
		catalog.tracksExpiry = time.Now().Add(historyCatalogTTL)
	}
	for _, id := range ids {
		if item, ok := catalog.tracks[id]; ok {
			metadata[id] = item
		} else {
			missing = append(missing, id)
		}
	}
	catalog.mu.Unlock()

	const batchSize = 100
	for start := 0; start < len(missing) && ctx.Err() == nil; start += batchSize {
		ids := missing[start:min(start+batchSize, len(missing))]
		batch, err := a.yandex.trackMetadata(ctx, ids)
		if err != nil {
			continue
		}
		found := make(map[string]track, len(batch))
		for _, item := range batch {
			found[string(item.ID)] = item
		}
		catalog.mu.Lock()
		for _, id := range ids {
			if item, ok := found[id]; ok {
				metadata[id] = item
				catalog.tracks[id] = item
			}
		}
		catalog.mu.Unlock()
	}
	return metadata
}

func (a *app) historyGenreLabels(ctx context.Context) map[string]string {
	catalog := &a.historyCatalog
	catalog.mu.Lock()
	if time.Now().Before(catalog.labelsExpiry) {
		labels := catalog.labels
		catalog.mu.Unlock()
		return labels
	}
	catalog.mu.Unlock()

	labels := a.yandex.genreLabels(ctx)
	if labels != nil {
		catalog.mu.Lock()
		catalog.labels = labels
		catalog.labelsExpiry = time.Now().Add(historyCatalogTTL)
		catalog.mu.Unlock()
	}
	return labels
}
