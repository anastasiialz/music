package main

import (
	"errors"
	"net/http"
	"time"
)

type collectorGrant struct {
	code      deviceCode
	nextPoll  time.Time
	expiresAt time.Time
}

func (a *app) likesSyncStatus(w http.ResponseWriter, r *http.Request) {
	_, uid, _ := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	if a.likesSync == nil {
		problem(w, 503, "Фоновая синхронизация недоступна.")
		return
	}
	info, err := a.likesSync.status(r.Context(), uid)
	if err != nil {
		problem(w, 500, "Не удалось прочитать статус синхронизации.")
		return
	}
	respond(w, 200, info)
}

func (a *app) stopLikesSync(w http.ResponseWriter, r *http.Request) {
	s, uid, _ := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	if a.likesSync == nil {
		problem(w, 503, "Фоновая синхронизация недоступна.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == "" || !time.Now().Before(s.expiresAt) {
		problem(w, 401, "Войдите через Яндекс, чтобы управлять синхронизацией.")
		return
	}
	if err := a.likesSync.disable(r.Context(), uid); err != nil {
		problem(w, 500, "Не удалось выключить синхронизацию. Попробуйте ещё раз.")
		return
	}
	s.collector = nil
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) setHistorySync(w http.ResponseWriter, r *http.Request) {
	s, uid, _ := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	if a.likesSync == nil {
		problem(w, 503, "Фоновая синхронизация недоступна.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == "" || !time.Now().Before(s.expiresAt) {
		problem(w, 401, "Войдите через Яндекс, чтобы управлять синхронизацией.")
		return
	}
	err := a.likesSync.setHistoryEnabled(r.Context(), uid, r.Method == http.MethodPut)
	if errors.Is(err, errHistoryNeedsCollector) {
		problem(w, 409, "Сначала подключите фоновый сбор лайков.")
		return
	}
	if err != nil {
		problem(w, 500, "Не удалось изменить сбор истории. Попробуйте ещё раз.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) startLikesSyncLogin(w http.ResponseWriter, r *http.Request) {
	s, uid, _ := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	if a.likesSync == nil {
		problem(w, 503, "Фоновая синхронизация недоступна.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == "" || !time.Now().Before(s.expiresAt) {
		problem(w, 401, "Войдите через Яндекс, чтобы управлять синхронизацией.")
		return
	}
	s.collector = nil
	code, err := a.yandex.start(r.Context(), musicScope, "My Music Library Likes Sync")
	if err != nil {
		problem(w, 502, "Яндекс не выдал код для синхронизации. Попробуйте ещё раз.")
		return
	}
	now := time.Now()
	interval := max(1, code.Interval)
	s.collector = &collectorGrant{code: code, nextPoll: now.Add(time.Duration(interval) * time.Second),
		expiresAt: now.Add(time.Duration(code.ExpiresIn) * time.Second)}
	respond(w, 200, map[string]any{
		"userCode": code.UserCode, "interval": interval, "verificationUrl": "https://oauth.yandex.ru/device",
	})
}

func (a *app) pollLikesSyncLogin(w http.ResponseWriter, r *http.Request) {
	s, uid, _ := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	if a.likesSync == nil {
		problem(w, 503, "Фоновая синхронизация недоступна.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.token == "" || !now.Before(s.expiresAt) {
		problem(w, 401, "Войдите через Яндекс, чтобы управлять синхронизацией.")
		return
	}
	grant := s.collector
	if grant == nil || !now.Before(grant.expiresAt) {
		s.collector = nil
		problem(w, 410, "Срок действия кода истёк. Запросите новый.")
		return
	}
	pending := func() {
		respond(w, 202, map[string]any{"ready": false, "interval": max(1, grant.code.Interval)})
	}
	if now.Before(grant.nextPoll) {
		pending()
		return
	}
	grant.nextPoll = now.Add(time.Duration(max(1, grant.code.Interval)) * time.Second)
	token, err := a.yandex.poll(r.Context(), grant.code.DeviceCode)
	if err != nil {
		problem(w, 502, "Не удалось проверить код. Запросите новый.")
		return
	}
	switch token.Error {
	case "authorization_pending":
		pending()
		return
	case "slow_down":
		grant.code.Interval = max(1, grant.code.Interval) + 5
		grant.nextPoll = now.Add(time.Duration(grant.code.Interval) * time.Second)
		pending()
		return
	case "expired_token", "invalid_grant", "invalid_device_code":
		s.collector = nil
		problem(w, 410, "Срок действия кода истёк. Запросите новый.")
		return
	case "access_denied", "invalid_scope":
		s.collector = nil
		problem(w, 403, "Доступ к Яндекс Музыке для синхронизации не подтверждён.")
		return
	}
	s.collector = nil
	if token.Error != "" || token.AccessToken == "" {
		problem(w, 502, "Яндекс не завершил авторизацию. Запросите новый код.")
		return
	}
	if !token.hasScopes(musicScope) {
		problem(w, 403, "Фоновому сборщику нужно только право чтения Яндекс Музыки. Яндекс выдал другой набор прав.")
		return
	}
	collectorUID, err := a.yandex.accountUID(r.Context(), token.AccessToken)
	if err != nil {
		problem(w, 502, "Не удалось проверить аккаунт Яндекс Музыки. Запросите новый код.")
		return
	}
	if collectorUID != uid {
		problem(w, 403, "Подтвердите код в том же аккаунте Яндекса, под которым открыта фонотека.")
		return
	}
	credential := likesCredential{Token: token.AccessToken}
	if token.ExpiresIn > 0 {
		credential.ExpiresAt = now.Add(time.Duration(token.ExpiresIn) * time.Second)
	}
	if err := a.likesSync.enable(r.Context(), uid, credential); err != nil {
		problem(w, 500, "Не удалось сохранить доступ для синхронизации. Запросите новый код.")
		return
	}
	respond(w, 200, map[string]bool{"ready": true})
}
