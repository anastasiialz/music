package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"strings"
	"time"
)

func collectionAIState(label sql.NullString) string {
	if !label.Valid {
		return "unknown"
	}
	switch strings.ToLower(strings.Join(strings.Fields(label.String), " ")) {
	case "":
		return "none"
	case "трек полностью создан с использованием ии", "track was fully made with ai":
		return "full"
	case "трек частично создан с использованием ии", "track was partly made with ai":
		return "partial"
	case "возможно, трек создан с использованием ии", "track may have been made with ai":
		return "possible"
	default:
		return "other"
	}
}

func (a *app) runCollectionCredits(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-timer.C:
			delay, err := a.refreshCollectionCredit(ctx, now)
			if err != nil && ctx.Err() == nil {
				log.Printf("Cannot update collection track credits: %v", err)
			}
			timer.Reset(delay)
		}
	}
}

// The unauthenticated catalog is indexed independently from likes sync.
// Each failure is retried later without replacing a known label (even "").
func (a *app) refreshCollectionCredit(ctx context.Context, now time.Time) (time.Duration, error) {
	const idle = 30 * time.Second
	db := a.libraryStore.db
	var id string
	err := db.QueryRowContext(ctx, `SELECT DISTINCT l.track_id
		FROM library_likes l LEFT JOIN collection_credits c ON c.track_id = l.track_id
		WHERE l.track_id GLOB '[1-9]*' AND l.track_id NOT GLOB '*[^0-9]*'
		  AND COALESCE(c.retry_at_ns, 0) <= ?
		ORDER BY COALESCE(c.retry_at_ns, 0), l.track_id LIMIT 1`, now.UnixNano()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return idle, nil
	}
	if err != nil {
		return idle, err
	}
	request, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	label, fetchErr := a.yandex.trackAIUsage(request, id)
	return saveCollectionCredit(ctx, db, now, id, label, fetchErr)
}

func saveCollectionCredit(ctx context.Context, db *sql.DB, now time.Time, id, label string, fetchErr error) (time.Duration, error) {
	delay, retry, value := time.Second, 7*24*time.Hour, any(label)
	if fetchErr != nil {
		delay, retry, value = 10*time.Second, time.Hour, nil
	}
	_, err := db.ExecContext(ctx, `INSERT INTO collection_credits (track_id, label, retry_at_ns) VALUES (?, ?, ?)
		ON CONFLICT (track_id) DO UPDATE SET label = COALESCE(excluded.label, collection_credits.label),
		retry_at_ns = excluded.retry_at_ns`, id, value, now.Add(retry).UnixNano())
	return delay, err
}
