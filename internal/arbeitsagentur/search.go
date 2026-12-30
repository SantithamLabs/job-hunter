package arbeitsagentur

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

type SearchOptions struct {
	RequestOptions
	Terms    []string
	Location string
	Radius   int
	Limit    int
	MaxPages int
}

type RequestOptions struct {
	Interval time.Duration
	Timeout  time.Duration
	Retries  int
}

func (o SearchOptions) Validate() error {
	if len(o.Terms) == 0 || strings.TrimSpace(o.Location) == "" {
		return errors.New("search terms and a location or postal code are required")
	}
	for _, term := range o.Terms {
		if strings.TrimSpace(term) == "" {
			return errors.New("search terms must not be empty")
		}
	}
	if o.Radius < 0 || o.Radius > 200 {
		return errors.New("radius must be between 0 (portal default) and 200 kilometres")
	}
	if o.Limit < 1 || o.MaxPages < 1 {
		return errors.New("limit and max-pages must be positive")
	}
	return o.RequestOptions.Validate()
}

func (o RequestOptions) Validate() error {
	if o.Interval < time.Second || o.Interval > time.Hour || o.Timeout <= 0 || o.Timeout > 10*time.Minute {
		return errors.New("interval must be between one second and one hour; timeout must be positive and at most ten minutes")
	}
	if o.Retries < 0 || o.Retries > 5 {
		return errors.New("retries must be between 0 and 5")
	}
	return nil
}

func (o SearchOptions) searchURL(term string, page int) string {
	query := url.Values{
		"suchbereich": {"jobs"}, "was": {strings.TrimSpace(term)},
		"wo": {strings.TrimSpace(o.Location)}, "veroeffentlichtseit": {"7"},
		"page": {strconv.Itoa(page)},
	}
	if o.Radius != 0 {
		query.Set("umkreis", strconv.Itoa(o.Radius))
	}
	return "https://www.arbeitsagentur.de/jobsuche/suche?" + query.Encode()
}

type searchPage struct {
	URLs    []string
	Number  int
	HasMore bool
}

func parseSearchPage(data []byte) (searchPage, error) {
	z := html.NewTokenizer(bytes.NewReader(data))
	z.SetMaxBuf(8 << 20)
	base, _ := url.Parse("https://www.arbeitsagentur.de/jobsuche/")
	page := searchPage{}
	seen := make(map[string]bool)
	metadataFound := false
	resultsExpected := false
	for {
		switch z.Next() {
		case html.ErrorToken:
			if err := z.Err(); err != io.EOF {
				return page, fmt.Errorf("read search HTML: %w", err)
			}
			if len(page.URLs) == 0 && !metadataFound {
				return page, errors.New("unrecognized search page; no result links or search metadata")
			}
			if len(page.URLs) == 0 && resultsExpected {
				return page, errors.New("search metadata reports results but result links are missing")
			}
			if len(page.URLs) == 0 && page.HasMore {
				return page, errors.New("search page has more results but contains no result links")
			}
			return page, nil
		case html.StartTagToken:
			token := z.Token()
			id := attribute(token, "id")
			if token.Data == "a" && strings.HasPrefix(id, "ergebnisliste-item-") {
				link, err := url.Parse(attribute(token, "href"))
				if err != nil {
					return page, errors.New("invalid job link in search results")
				}
				source, err := sourcePostingURL(base.ResolveReference(link).String())
				if err != nil {
					return page, fmt.Errorf("invalid result link: %w", err)
				}
				if !seen[source.URL] {
					page.URLs = append(page.URLs, source.URL)
					seen[source.URL] = true
				}
			}
			if token.Data == "button" && id == "ergebnisliste-ladeweitere-button" && !hasAttribute(token, "disabled") {
				page.HasMore = true
			}
			if token.Data == "script" && id == "ng-state" && z.Next() == html.TextToken {
				var state struct {
					Search *struct {
						Page  int `json:"page"`
						Size  int `json:"size"`
						Total int `json:"maxErgebnisse"`
					} `json:"suchergebnis"`
				}
				if err := json.Unmarshal(z.Text(), &state); err != nil {
					return page, errors.New("invalid search page metadata")
				}
				if state.Search != nil {
					s := state.Search
					if s.Page < 1 || s.Size < 1 || s.Total < 0 {
						return page, errors.New("invalid search pagination metadata")
					}
					metadataFound = true
					resultsExpected = s.Total > 0
					page.Number = s.Page
					// Division avoids multiplying untrusted pagination values.
					page.HasMore = page.HasMore || (s.Total > 0 && (s.Total-1)/s.Size >= s.Page)
				}
			}
		}
	}
}

func attribute(token html.Token, name string) string {
	for _, attr := range token.Attr {
		if attr.Key == name {
			return attr.Val
		}
	}
	return ""
}

func hasAttribute(token html.Token, name string) bool {
	for _, attr := range token.Attr {
		if attr.Key == name {
			return true
		}
	}
	return false
}
