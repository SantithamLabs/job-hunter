package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"

	"github.com/haikoschol/job-hunter/internal/arbeitsagentur"
	"github.com/haikoschol/job-hunter/internal/jobstore"
	"github.com/jackc/pgx/v5/pgconn"
)

type postingStore interface {
	Save(context.Context, jobstore.SourcePosting, jobstore.Job) (int64, error)
}

func importFiles(ctx context.Context, store postingStore, paths []string, output io.Writer, logger *slog.Logger) int {
	encoder := json.NewEncoder(output)
	status := 0
	for _, path := range paths {
		if ctx.Err() != nil {
			logger.Error("import cancelled")
			return 1
		}
		postings, err := extractFile(path)
		if err != nil {
			logger.Error("extraction failed", "file", path, "error", err.Error())
			status = 1
		}
		for _, posting := range postings {
			if ctx.Err() != nil {
				logger.Error("import cancelled")
				return 1
			}
			source, job, err := arbeitsagentur.Convert(posting)
			if err != nil {
				logger.Error("cannot convert posting", "file", path, "error", err.Error())
				status = 1
				continue
			}
			id, err := store.Save(ctx, source, job)
			if err != nil {
				logger.Error("cannot save posting", "file", path, "reference", source.ExternalID, "error", importError(err))
				status = 1
				continue
			}
			if err := encoder.Encode(struct {
				File       string `json:"file"`
				JobID      int64  `json:"jobId"`
				ExternalID string `json:"externalId"`
			}{path, id, source.ExternalID}); err != nil {
				logger.Error("cannot write import result", "error", err.Error())
				return 1
			}
		}
	}
	return status
}

func importError(err error) string {
	for _, known := range []error{context.Canceled, context.DeadlineExceeded, jobstore.ErrSourceConflict} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return "database operation failed (SQLSTATE " + pgErr.Code + ")"
	}
	return "database operation failed; check connectivity and server logs"
}
