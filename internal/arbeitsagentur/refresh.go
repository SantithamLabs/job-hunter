package arbeitsagentur

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/haikoschol/job-hunter/internal/jobstore"
	"golang.org/x/net/html"
)

type RefreshOptions struct {
	RequestOptions
	Limit   int
	AfterID int64
}

func (o RefreshOptions) Validate() error {
	if o.Limit < 1 || o.Limit > 10000 || o.AfterID < 0 {
		return errors.New("limit must be between 1 and 10000; after-id must not be negative")
	}
	return o.RequestOptions.Validate()
}

type refreshStore interface {
	ListSources(context.Context, string, int64, int) ([]jobstore.SourcePosting, error)
	SaveIfUnchanged(context.Context, jobstore.SourcePosting, jobstore.SourcePosting, jobstore.Job) (int64, error)
	MarkUnavailable(context.Context, jobstore.SourcePosting, string) (int64, error)
}

type RefreshStats struct {
	Fetched      int
	Saved        int
	Unavailable  int
	Failed       int
	LastSourceID int64
	HasMore      bool
}

func Refresh(ctx context.Context, options RefreshOptions, store refreshStore, output io.Writer, logger *slog.Logger) (RefreshStats, error) {
	if err := options.Validate(); err != nil {
		return RefreshStats{}, err
	}
	fetcher := newFetcher(options.RequestOptions, logger)
	return refreshPostings(ctx, options, fetcher.get, store, output, logger)
}

func refreshPostings(ctx context.Context, options RefreshOptions, get func(context.Context, string) ([]byte, error), store refreshStore, output io.Writer, logger *slog.Logger) (RefreshStats, error) {
	stats := RefreshStats{LastSourceID: options.AfterID}
	postings, err := store.ListSources(ctx, "https://www.arbeitsagentur.de", options.AfterID, options.Limit+1)
	if err != nil {
		return stats, errors.New("cannot list known postings; check database connectivity and server logs")
	}
	stats.HasMore = len(postings) > options.Limit
	if stats.HasMore {
		postings = postings[:options.Limit]
	}
	encoder := json.NewEncoder(output)
	for _, previous := range postings {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		// A stored URL must still identify the source we intend to refresh.
		requested, err := sourcePostingURL(previous.URL)
		if err != nil || requested.BaseURL != previous.BaseURL ||
			(previous.ExternalID != "" && previous.ExternalID != requested.ExternalID) {
			stats.Failed++
			stats.LastSourceID = previous.ID
			logger.Error("invalid stored posting URL", "sourceId", previous.ID)
			continue
		}
		stats.Fetched++
		data, err := get(ctx, requested.URL)
		if ctx.Err() != nil {
			return stats, ctx.Err()
		}
		if errors.Is(err, ErrBlocked) {
			stats.Failed++
			return stats, err
		}
		status := ""
		var id int64
		switch {
		case errors.Is(err, ErrRemoved):
			status = "removed"
			id, err = store.MarkUnavailable(ctx, previous, status)
			if err != nil {
				err = errors.New("cannot update availability; database operation failed or posting changed during retrieval")
			}
		case err == nil:
			var source jobstore.SourcePosting
			var job jobstore.Job
			source, job, err = parseFetchedPosting(data, requested.URL)
			if err == nil {
				status = source.Status
				id, err = store.SaveIfUnchanged(ctx, previous, source, job)
				if err != nil {
					err = errors.New("cannot save refreshed posting; database operation failed or posting changed during retrieval")
				}
			}
		}
		stats.LastSourceID = previous.ID
		if err != nil {
			stats.Failed++
			logger.Error("posting refresh failed", "sourceId", previous.ID, "url", requested.URL, "error", err.Error())
			continue
		}
		if status == "removed" {
			stats.Unavailable++
		} else {
			stats.Saved++
		}
		if err := encoder.Encode(struct {
			SourceID int64  `json:"sourceId"`
			JobID    int64  `json:"jobId"`
			URL      string `json:"url"`
			Status   string `json:"status"`
		}{previous.ID, id, requested.URL, status}); err != nil {
			return stats, errors.New("cannot write refresh result")
		}
	}
	if stats.Failed > 0 {
		return stats, fmt.Errorf("%d postings failed to refresh; retry this batch before advancing after-id", stats.Failed)
	}
	return stats, nil
}

func removedPage(data []byte) bool {
	z := html.NewTokenizer(bytes.NewReader(data))
	missing, confirmed := false, false
	for {
		switch z.Next() {
		case html.ErrorToken:
			return z.Err() == io.EOF && missing && confirmed
		case html.StartTagToken:
			token := z.Token()
			if attribute(token, "id") == "details-not-found" {
				missing = true
			}
			if token.Data == "script" && attribute(token, "id") == "ng-state" && z.Next() == html.TextToken {
				var state struct {
					Error int `json:"jobdetail-error"`
				}
				if json.Unmarshal(z.Text(), &state) == nil && (state.Error == 404 || state.Error == 410) {
					confirmed = true
				}
			}
		}
	}
}

func postingAvailability(validThrough string, now time.Time) (string, error) {
	if validThrough == "" {
		return "active", nil
	}
	if deadline, err := time.Parse(time.RFC3339, validThrough); err == nil {
		if !now.Before(deadline) {
			return "expired", nil
		}
		return "active", nil
	}
	deadline, err := time.Parse(time.DateOnly, validThrough)
	if err != nil {
		return "", errors.New("invalid posting expiry date")
	}
	zone, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		return "", errors.New("cannot load portal time zone")
	}
	now = now.In(zone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if deadline.Before(today) {
		return "expired", nil
	}
	return "active", nil
}
