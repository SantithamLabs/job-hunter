package arbeitsagentur

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/haikoschol/job-hunter/internal/jobposting"
	"github.com/haikoschol/job-hunter/internal/jobstore"
)

type postingStore interface {
	Save(context.Context, jobstore.SourcePosting, jobstore.Job) (int64, error)
}

type ImportStats struct {
	SearchPages int
	Fetched     int
	Saved       int
	Failed      int
}

func Import(ctx context.Context, options SearchOptions, store postingStore, output io.Writer, logger *slog.Logger) (ImportStats, error) {
	if err := options.Validate(); err != nil {
		return ImportStats{}, err
	}
	fetcher := newFetcher(options.RequestOptions, logger)
	return importPages(ctx, options, fetcher.get, store, output, logger)
}

func importPages(ctx context.Context, options SearchOptions, get func(context.Context, string) ([]byte, error), store postingStore, output io.Writer, logger *slog.Logger) (ImportStats, error) {
	stats := ImportStats{}
	seenJobs := make(map[string]bool)
	seenTerms := make(map[string]bool)
	encoder := json.NewEncoder(output)
	for _, term := range options.Terms {
		term = strings.TrimSpace(term)
		if seenTerms[term] {
			continue
		}
		seenTerms[term] = true
		seenPages := make(map[string]bool)
		for number := 1; ; number++ {
			if err := ctx.Err(); err != nil {
				return stats, err
			}
			if stats.Fetched >= options.Limit {
				return stats, importResult(stats)
			}
			if stats.SearchPages >= options.MaxPages {
				return stats, errors.New("search page limit reached; import is incomplete")
			}
			searchURL := options.searchURL(term, number)
			stats.SearchPages++
			data, err := get(ctx, searchURL)
			if err != nil {
				stats.Failed++
				logger.Error("search retrieval failed", "url", searchURL, "error", err.Error())
				if errors.Is(err, ErrBlocked) || ctx.Err() != nil {
					return stats, err
				}
				break
			}
			page, err := parseSearchPage(data)
			if err == nil && page.Number != 0 && page.Number != number {
				err = errors.New("portal returned a different search page than requested")
			}
			signature := strings.Join(page.URLs, "\n")
			if err == nil && len(page.URLs) > 0 && seenPages[signature] {
				err = errors.New("portal repeated an earlier search page")
			}
			if err != nil {
				stats.Failed++
				logger.Error("search parsing failed", "url", searchURL, "error", err.Error())
				break
			}
			seenPages[signature] = true
			for _, rawURL := range page.URLs {
				if ctx.Err() != nil {
					return stats, ctx.Err()
				}
				if stats.Fetched >= options.Limit {
					return stats, importResult(stats)
				}
				if seenJobs[rawURL] {
					continue
				}
				seenJobs[rawURL] = true
				stats.Fetched++
				data, err := get(ctx, rawURL)
				if err != nil {
					stats.Failed++
					logger.Error("posting retrieval failed", "url", rawURL, "error", err.Error())
					if errors.Is(err, ErrBlocked) || ctx.Err() != nil {
						return stats, err
					}
					continue
				}
				source, job, err := parseFetchedPosting(data, rawURL)
				if err != nil {
					stats.Failed++
					logger.Error("posting parsing failed", "url", rawURL, "error", err.Error())
					continue
				}
				id, err := store.Save(ctx, source, job)
				if err != nil {
					stats.Failed++
					logger.Error("posting storage failed", "url", rawURL, "error", "database operation failed; check connectivity and server logs")
					continue
				}
				stats.Saved++
				if err := encoder.Encode(struct {
					URL        string `json:"url"`
					JobID      int64  `json:"jobId"`
					ExternalID string `json:"externalId"`
				}{source.URL, id, source.ExternalID}); err != nil {
					return stats, errors.New("cannot write import result")
				}
			}
			if !page.HasMore {
				break
			}
		}
	}
	return stats, importResult(stats)
}

func parseFetchedPosting(data []byte, rawURL string) (jobstore.SourcePosting, jobstore.Job, error) {
	postings, err := jobposting.ParseHTML(bytes.NewReader(data))
	if err != nil {
		return jobstore.SourcePosting{}, jobstore.Job{}, err
	}
	if len(postings) != 1 {
		return jobstore.SourcePosting{}, jobstore.Job{}, errors.New("expected exactly one JobPosting on a detail page")
	}
	posting := postings[0]
	requested, err := sourcePostingURL(rawURL)
	if err != nil {
		return requested, jobstore.Job{}, err
	}
	if posting.Identifier != "" && posting.Identifier != requested.ExternalID {
		return requested, jobstore.Job{}, errors.New("JobPosting identity differs from the requested detail page")
	}
	if posting.URL != "" {
		declared, err := sourcePostingURL(posting.URL)
		if err == nil && declared.ExternalID != requested.ExternalID {
			return requested, jobstore.Job{}, errors.New("JobPosting URL differs from the requested detail page")
		}
		if err != nil && posting.Identifier == "" {
			return requested, jobstore.Job{}, errors.New("an external JobPosting URL requires a matching portal reference")
		}
	}
	// Syndicated postings advertise an external URL; the retrieved portal page
	// and its matching reference identify the source we actually imported.
	posting.URL = requested.URL
	source, job, err := Convert(posting)
	if err != nil {
		return source, job, err
	}
	source.Status, err = postingAvailability(posting.ValidThrough, time.Now())
	if err != nil {
		return source, job, err
	}
	job.Status = source.Status
	return source, job, nil
}

func importResult(stats ImportStats) error {
	if stats.Failed > 0 {
		return fmt.Errorf("%d search pages or postings failed", stats.Failed)
	}
	return nil
}
