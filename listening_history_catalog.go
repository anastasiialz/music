package main

import (
	"context"
	"log"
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
	if len(ids) == 0 {
		return metadata
	}
	var saved map[string]track
	if a.libraryStore != nil {
		var err error
		saved, err = a.libraryStore.trackIdentities(ctx, ids)
		if err != nil {
			log.Printf("Cannot read saved track identities: %v", err)
		}
	}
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

	for start := 0; start < len(missing) && ctx.Err() == nil; start += catalogTrackBatchSize {
		ids := missing[start:min(start+catalogTrackBatchSize, len(missing))]
		at := time.Now()
		batch, err := a.yandex.trackMetadata(ctx, ids)
		if err != nil {
			continue
		}
		found := make(map[string]track, len(batch))
		for _, item := range batch {
			found[string(item.ID)] = item
		}
		var toArchive []track
		catalog.mu.Lock()
		for _, id := range ids {
			if item, ok := found[id]; ok {
				metadata[id] = item
				catalog.tracks[id] = item
				toArchive = append(toArchive, item)
			}
		}
		catalog.mu.Unlock()
		if a.libraryStore != nil {
			if err := a.libraryStore.saveTrackIdentities(ctx, toArchive, at); err != nil {
				log.Printf("Cannot archive track identities: %v", err)
			}
		}
	}
	for id, item := range saved {
		metadata[id] = metadata[id].withSavedIdentity(item)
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
