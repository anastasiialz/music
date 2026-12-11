package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (y yandex) trackAIUsage(ctx context.Context, id string) (string, error) {
	var info struct {
		Result struct {
			Credits []struct {
				Title string `json:"title"`
				Value string `json:"value"`
			} `json:"credits"`
		} `json:"result"`
	}
	if err := y.request(ctx, y.musicURL+"/tracks/"+id+"/credits", "", nil, &info); err != nil {
		return "", err
	}
	if info.Result.Credits == nil {
		return "", errors.New("missing track credits in Yandex response")
	}
	for _, credit := range info.Result.Credits {
		title := strings.TrimSpace(credit.Title)
		value := strings.TrimSpace(credit.Value)
		if value != "" && value != "-" && (strings.EqualFold(title, "Использование ИИ") || strings.EqualFold(title, "AI use")) {
			return value, nil
		}
	}
	return "", nil
}

func (a *app) cachedTrackAIUsage(ctx context.Context, id string) (string, error) {
	catalog := &a.historyCatalog
	catalog.mu.Lock()
	if !time.Now().Before(catalog.aiExpiry) {
		catalog.aiCredits = make(map[string]string)
		catalog.aiExpiry = time.Now().Add(historyCatalogTTL)
	}
	label, found := catalog.aiCredits[id]
	if catalog.aiRequests == nil {
		catalog.aiRequests = make(chan struct{}, 4)
	}
	requests := catalog.aiRequests
	catalog.mu.Unlock()
	if found {
		return label, nil
	}

	select {
	case requests <- struct{}{}:
		defer func() { <-requests }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	catalog.mu.Lock()
	label, found = catalog.aiCredits[id]
	catalog.mu.Unlock()
	if found {
		return label, nil
	}
	label, err := a.yandex.trackAIUsage(ctx, id)
	if err == nil {
		catalog.mu.Lock()
		catalog.aiCredits[id] = label
		catalog.mu.Unlock()
	}
	return label, err
}

func (a *app) historyTrackAI(w http.ResponseWriter, r *http.Request) {
	_, uid, _ := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	rawID, _, _ := strings.Cut(r.PathValue("track"), ":")
	id, err := strconv.ParseUint(rawID, 10, 64)
	if err != nil || id == 0 {
		problem(w, http.StatusBadRequest, "Не удалось прочитать идентификатор трека.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	label, err := a.cachedTrackAIUsage(ctx, strconv.FormatUint(id, 10))
	if err != nil {
		problem(w, http.StatusBadGateway, "Не удалось получить сведения об использовании ИИ.")
		return
	}
	respond(w, http.StatusOK, struct {
		Label string `json:"label,omitempty"`
	}{label})
}
