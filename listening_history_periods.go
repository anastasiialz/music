package main

import (
	"context"
	"net/http"
	"sort"
	"strings"
)

type historyPeriodSummary struct {
	Period  string `json:"period"`
	Records int    `json:"records"`
	Leader  struct {
		ID       string `json:"id"`
		Title    string `json:"title,omitempty"`
		Count    int    `json:"count"`
		CoverURL string `json:"coverUrl,omitempty"`
	} `json:"leader"`
}

type historyPeriods struct {
	Months []historyPeriodSummary `json:"months"`
	Years  []historyPeriodSummary `json:"years"`
}

func (s *libraryStore) historyPeriods(ctx context.Context, uid int64) (historyPeriods, error) {
	periods := historyPeriods{Months: []historyPeriodSummary{}, Years: []historyPeriodSummary{}}
	// Add the monthly counts per track before choosing each year's leader.
	rows, err := s.db.QueryContext(ctx, `WITH monthly AS (
		SELECT substr(played_on, 1, 7) AS period, track_id, COUNT(*) AS records
		FROM listening_history WHERE account_uid = ? GROUP BY 1, track_id
	), track_counts AS (
		SELECT period, track_id, records FROM monthly
		UNION ALL
		SELECT substr(period, 1, 4), track_id, SUM(records) FROM monthly
		GROUP BY 1, track_id
	), ranked AS (
		SELECT period, track_id, records,
			SUM(records) OVER (PARTITION BY period) AS total,
			ROW_NUMBER() OVER (PARTITION BY period ORDER BY records DESC, track_id) AS position
		FROM track_counts
	)
	SELECT period, total, track_id, records FROM ranked WHERE position = 1 ORDER BY period`, uid)
	if err != nil {
		return periods, err
	}
	defer rows.Close()
	for rows.Next() {
		var row historyPeriodSummary
		if err := rows.Scan(&row.Period, &row.Records, &row.Leader.ID, &row.Leader.Count); err != nil {
			return periods, err
		}
		if len(row.Period) == len("2006") {
			periods.Years = append(periods.Years, row)
		} else {
			periods.Months = append(periods.Months, row)
		}
	}
	return periods, rows.Err()
}

func (a *app) historyPeriods(w http.ResponseWriter, r *http.Request) {
	_, uid, _ := a.librarySession(w, r)
	if uid == 0 {
		return
	}
	ctx := r.Context()
	periods, err := a.libraryStore.historyPeriods(ctx, uid)
	if err != nil {
		problem(w, http.StatusInternalServerError, "Не удалось прочитать историю по месяцам и годам.")
		return
	}

	leaders := make(map[string]bool)
	for _, rows := range [][]historyPeriodSummary{periods.Months, periods.Years} {
		for _, row := range rows {
			leaders[row.Leader.ID] = true
		}
	}
	ids := make([]string, 0, len(leaders))
	for id := range leaders {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	metadata := a.historyTrackMetadata(ctx, ids)
	for _, rows := range [][]historyPeriodSummary{periods.Months, periods.Years} {
		for i := range rows {
			leader := &rows[i].Leader
			track := metadata[leader.ID]
			leader.Title = strings.TrimSpace(track.Title)
			leader.CoverURL = track.coverURL()
		}
	}
	respond(w, http.StatusOK, periods)
}
