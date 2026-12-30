package arbeitsagentur

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
)

var ErrBlocked = errors.New("portal access blocked; import stopped")
var ErrRemoved = errors.New("source posting is no longer available")

type fetcher struct {
	client   *http.Client
	interval time.Duration
	retries  int
	next     time.Time
	logger   *slog.Logger
}

type temporaryError struct{ message string }

func (e *temporaryError) Error() string { return e.message }

func newFetcher(options RequestOptions, logger *slog.Logger) *fetcher {
	return &fetcher{
		client: &http.Client{Timeout: options.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		interval: options.Interval, retries: options.Retries, logger: logger,
	}
}

func (f *fetcher) get(ctx context.Context, rawURL string) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		data, err := f.follow(ctx, rawURL)
		if err == nil {
			return data, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var temporary *temporaryError
		if !errors.As(err, &temporary) || attempt >= f.retries {
			return nil, err
		}
		f.logger.Warn("retrying retrieval", "url", rawURL, "retry", attempt+1, "error", err.Error())
		if err := wait(ctx, f.interval*time.Duration(1<<attempt)); err != nil {
			return nil, err
		}
	}
}

func (f *fetcher) follow(ctx context.Context, rawURL string) ([]byte, error) {
	original, err := url.Parse(rawURL)
	if err != nil || !allowedURL(original) {
		return nil, errors.New("only public Arbeitsagentur search and job detail URLs are supported")
	}
	current := original
	for redirects := 0; redirects <= 5; redirects++ {
		if err := wait(ctx, time.Until(f.next)); err != nil {
			return nil, err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, current.String(), nil)
		if err != nil {
			return nil, errors.New("invalid retrieval request")
		}
		request.Header.Set("User-Agent", "JobHunter/1.0")
		request.Header.Set("Accept", "text/html,application/xhtml+xml")
		f.next = time.Now().Add(f.interval)
		response, err := f.client.Do(request)
		if err != nil {
			return nil, &temporaryError{"HTTP request failed; check connectivity"}
		}
		if response.StatusCode >= 300 && response.StatusCode < 400 {
			next, locationErr := response.Location()
			closeErr := response.Body.Close()
			if locationErr != nil || !samePage(original, next) {
				return nil, fmt.Errorf("%w: redirect leaves the requested public page or changes its search filters", ErrBlocked)
			}
			if closeErr != nil {
				return nil, errors.New("cannot close redirect response")
			}
			current = next
			continue
		}
		return readResponse(response)
	}
	return nil, errors.New("more than five redirects")
}

func allowedURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil ||
		(u.Host != "www.arbeitsagentur.de" && u.Host != "arbeitsagentur.de") {
		return false
	}
	if u.Path == "/jobsuche/suche" {
		return u.Query().Get("veroeffentlichtseit") == "7" &&
			strings.TrimSpace(u.Query().Get("was")) != "" && strings.TrimSpace(u.Query().Get("wo")) != ""
	}
	_, err := sourcePostingURL(u.String())
	return err == nil
}

func samePage(original, next *url.URL) bool {
	if !allowedURL(next) {
		return false
	}
	return original.Path == next.Path && original.Query().Encode() == next.Query().Encode()
}

func readResponse(response *http.Response) ([]byte, error) {
	defer func() { _ = response.Body.Close() }()
	status := response.StatusCode
	if status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests ||
		(status == http.StatusServiceUnavailable && response.Header.Get("Retry-After") != "") {
		message := fmt.Sprintf("HTTP %d", status)
		if retryAfter := response.Header.Get("Retry-After"); retryAfter != "" {
			message += "; Retry-After: " + retryAfter
		}
		return nil, fmt.Errorf("%w: %s", ErrBlocked, message)
	}
	if status == 408 || status == 425 || status == 500 || status == 502 || status == 503 || status == 504 {
		return nil, &temporaryError{fmt.Sprintf("HTTP %d", status)}
	}
	if status != http.StatusOK && status != http.StatusNotFound && status != http.StatusGone {
		return nil, fmt.Errorf("HTTP %d", status)
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || (mediaType != "text/html" && mediaType != "application/xhtml+xml") {
		return nil, errors.New("expected an HTML response")
	}
	const maximum = 8 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, maximum+1))
	if err != nil {
		return nil, &temporaryError{"cannot read HTTP response"}
	}
	if len(data) > maximum {
		return nil, errors.New("HTML response exceeds 8 MiB")
	}
	if blockedTitle(data) {
		return nil, fmt.Errorf("%w: access challenge page", ErrBlocked)
	}
	if status == http.StatusNotFound || status == http.StatusGone || removedPage(data) {
		return nil, fmt.Errorf("%w: HTTP %d", ErrRemoved, status)
	}
	return data, nil
}

func blockedTitle(data []byte) bool {
	z := html.NewTokenizer(bytes.NewReader(data))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return false
		case html.StartTagToken:
			if z.Token().Data != "title" || z.Next() != html.TextToken {
				continue
			}
			title := strings.ToLower(string(z.Text()))
			for _, marker := range []string{"captcha", "access denied", "zugriff verweigert", "verify you are human", "anmeldung erforderlich"} {
				if strings.Contains(title, marker) {
					return true
				}
			}
			return false
		}
	}
}

func wait(ctx context.Context, duration time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if duration <= 0 {
		return nil
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
