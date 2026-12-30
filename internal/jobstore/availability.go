package jobstore

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

func (s *Store) ListSources(ctx context.Context, baseURL string, afterID int64, limit int) ([]SourcePosting, error) {
	if strings.TrimSpace(baseURL) == "" || afterID < 0 || limit < 1 {
		return nil, errors.New("source base URL, non-negative cursor and positive limit are required")
	}
	rows, err := s.pool.Query(ctx, `SELECT js.id, s.id, s.name, s.base_url,
		COALESCE(js.external_id, ''), js.url, js.status, js.first_seen_at, js.last_seen_at, js.updated_at
		FROM job_sources js JOIN sources s ON s.id = js.source_id
		WHERE s.base_url = $1 AND js.id > $2 ORDER BY js.id LIMIT $3`, baseURL, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("list source postings: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (SourcePosting, error) {
		var source SourcePosting
		err := row.Scan(&source.ID, &source.SourceID, &source.Name, &source.BaseURL,
			&source.ExternalID, &source.URL, &source.Status, &source.FirstSeenAt, &source.LastSeenAt, &source.UpdatedAt)
		return source, err
	})
}

func (s *Store) MarkUnavailable(ctx context.Context, previous SourcePosting, status string) (int64, error) {
	if status != "expired" && status != "removed" {
		return 0, errors.New("unavailable status must be expired or removed")
	}
	var jobID int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var sourceID int64
		if err := tx.QueryRow(ctx, `SELECT id FROM sources WHERE base_url = $1 FOR UPDATE`, previous.BaseURL).Scan(&sourceID); err != nil {
			return fmt.Errorf("lock source: %w", err)
		}
		known, err := findSource(ctx, tx, previous.SourceKey)
		if err != nil {
			return err
		}
		if known.id != previous.ID || !known.updatedAt.Equal(previous.UpdatedAt) {
			return ErrSourceChanged
		}
		jobID = known.jobID
		if err := tx.QueryRow(ctx, `SELECT id FROM jobs WHERE id = $1 FOR UPDATE`, jobID).Scan(&jobID); err != nil {
			return fmt.Errorf("lock job: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE job_sources SET status = $2 WHERE id = $1`, known.id, status); err != nil {
			return fmt.Errorf("mark source unavailable: %w", err)
		}
		return syncJobStatus(ctx, tx, jobID)
	})
	if err != nil {
		return 0, err
	}
	return jobID, nil
}

func syncJobStatus(ctx context.Context, tx pgx.Tx, jobID int64) error {
	_, err := tx.Exec(ctx, `UPDATE jobs SET status = (
		SELECT CASE
			WHEN bool_or(status = 'active') THEN 'active'
			WHEN bool_or(status = 'unknown') THEN 'unknown'
			WHEN bool_or(status = 'expired') THEN 'expired'
			ELSE 'removed' END
		FROM job_sources WHERE job_id = $1
	) WHERE id = $1`, jobID)
	if err != nil {
		return fmt.Errorf("update job availability: %w", err)
	}
	return nil
}
