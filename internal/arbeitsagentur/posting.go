package arbeitsagentur

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/haikoschol/job-hunter/internal/jobposting"
	"github.com/haikoschol/job-hunter/internal/jobstore"
)

var referencePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
var countryPattern = regexp.MustCompile(`^[A-Z]{2}$`)

func Convert(posting jobposting.Posting) (jobstore.SourcePosting, jobstore.Job, error) {
	source, err := sourcePosting(posting)
	if err != nil {
		return jobstore.SourcePosting{}, jobstore.Job{}, err
	}
	if posting.HiringOrganization == nil || strings.TrimSpace(posting.HiringOrganization.Name) == "" {
		return source, jobstore.Job{}, errors.New("hiringOrganization.name is required for storage")
	}
	if strings.TrimSpace(posting.Title) == "" {
		return source, jobstore.Job{}, errors.New("title is required for storage")
	}
	job := jobstore.Job{
		Title: posting.Title, Description: posting.DescriptionText,
		ImmediateStart: posting.ImmediateStart,
		Employer: jobstore.Employer{Name: posting.HiringOrganization.Name,
			WebsiteURL: posting.HiringOrganization.URL, LogoURL: posting.HiringOrganization.Logo},
	}
	for _, field := range []struct {
		name   string
		value  string
		target **time.Time
	}{
		{"datePosted", posting.DatePosted, &job.DatePosted},
		{"validThrough", posting.ValidThrough, &job.ValidThrough},
		{"jobStartDate", posting.StartDate, &job.StartDate},
	} {
		if field.value == "" {
			continue
		}
		date, err := parseDate(field.value)
		if err != nil {
			return source, jobstore.Job{}, fmt.Errorf("%s: %w", field.name, err)
		}
		*field.target = &date
	}
	for i, location := range posting.Locations {
		if location.Address == nil || strings.TrimSpace(location.Address.Locality) == "" {
			return source, jobstore.Job{}, fmt.Errorf("jobLocation item %d needs addressLocality for storage", i+1)
		}
		address := location.Address
		if address.Country != "" && !countryPattern.MatchString(address.Country) {
			return source, jobstore.Job{}, fmt.Errorf("jobLocation item %d needs a two-letter uppercase addressCountry", i+1)
		}
		job.Locations = append(job.Locations, jobstore.Location{
			StreetAddress: address.StreetAddress, PostalCode: address.PostalCode,
			Locality: address.Locality, Region: address.Region, CountryCode: address.Country,
		})
	}
	seen := make(map[string]bool)
	for _, employmentType := range posting.EmploymentTypes {
		switch employmentType {
		case "FULL_TIME", "PART_TIME", "CONTRACTOR", "TEMPORARY", "INTERN", "VOLUNTEER", "PER_DIEM", "OTHER":
		default:
			return source, jobstore.Job{}, fmt.Errorf("unsupported employmentType %q", employmentType)
		}
		if !seen[employmentType] {
			job.EmploymentTypes = append(job.EmploymentTypes, employmentType)
			seen[employmentType] = true
		}
	}
	if posting.BaseSalary != nil {
		salary := posting.BaseSalary
		job.Compensation = &jobstore.Compensation{
			MinimumAmount: salary.MinimumAmount, MaximumAmount: salary.MaximumAmount,
			CurrencyCode: salary.Currency, Unit: salary.Unit,
		}
	}
	return source, job, nil
}

func sourcePosting(posting jobposting.Posting) (jobstore.SourcePosting, error) {
	source, err := sourcePostingURL(posting.URL)
	if err != nil {
		return source, err
	}
	if posting.Identifier != "" && posting.Identifier != source.ExternalID {
		return jobstore.SourcePosting{}, errors.New("identifier does not match the job detail URL")
	}
	return source, nil
}

func sourcePostingURL(rawURL string) (jobstore.SourcePosting, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.User != nil ||
		(u.Host != "www.arbeitsagentur.de" && u.Host != "arbeitsagentur.de") {
		return jobstore.SourcePosting{}, errors.New("url must be an HTTPS job detail URL on arbeitsagentur.de")
	}
	reference, ok := strings.CutPrefix(u.Path, "/jobsuche/jobdetail/")
	if !ok || !referencePattern.MatchString(reference) {
		return jobstore.SourcePosting{}, errors.New("url must contain a job detail reference")
	}
	u.Host = "www.arbeitsagentur.de"
	u.Path = "/jobsuche/jobdetail/" + reference
	u.RawPath, u.RawQuery, u.Fragment = "", "", ""
	u.ForceQuery = false
	return jobstore.SourcePosting{
		SourceKey: jobstore.SourceKey{BaseURL: "https://www.arbeitsagentur.de", ExternalID: reference, URL: u.String()},
		Name:      "Bundesagentur für Arbeit",
	}, nil
}

func parseDate(value string) (time.Time, error) {
	date, err := time.Parse(time.DateOnly, value)
	if err == nil {
		return date, nil
	}
	date, err = time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, errors.New("expected an ISO date or RFC3339 timestamp")
	}
	return time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC), nil
}
