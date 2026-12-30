package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/haikoschol/job-hunter/internal/arbeitsagentur"
)

type searchTerms []string

func (terms *searchTerms) String() string { return strings.Join(*terms, ", ") }

func (terms *searchTerms) Set(value string) error {
	*terms = append(*terms, value)
	return nil
}

func parseFetch(args []string, output io.Writer) (arbeitsagentur.SearchOptions, error) {
	options := arbeitsagentur.SearchOptions{}
	var terms searchTerms
	flags := flag.NewFlagSet("fetch", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.Usage = func() {
		_, _ = fmt.Fprintln(output, "usage: importer fetch --where LOCATION [--what TERM ...] [options]")
		_, _ = fmt.Fprintln(output, "Default search terms: IT, Fachinformatiker/in Systemintegration, Softwaretester.")
		flags.PrintDefaults()
	}
	flags.Var(&terms, "what", "search term; repeat for multiple searches (replaces defaults)")
	flags.StringVar(&options.Location, "where", "", "required location, postal code or region")
	flags.IntVar(&options.Radius, "radius", 0, "search radius in kilometres (0: portal default; maximum 200)")
	flags.IntVar(&options.Limit, "limit", 10, "maximum distinct detail pages attempted, including failures")
	flags.IntVar(&options.MaxPages, "max-pages", 20, "maximum search pages across all terms")
	requestFlags(flags, &options.RequestOptions)
	if err := flags.Parse(args); err != nil {
		return options, err
	}
	if flags.NArg() != 0 {
		return options, errors.New("unexpected positional arguments; use --where and --what")
	}
	if len(terms) == 0 {
		terms = searchTerms{"IT", "Fachinformatiker/in Systemintegration", "Softwaretester"}
	}
	options.Terms = terms
	return options, options.Validate()
}

func requestFlags(flags *flag.FlagSet, options *arbeitsagentur.RequestOptions) {
	flags.DurationVar(&options.Interval, "interval", 5*time.Second, "minimum pause between all HTTP request starts (1s to 1h)")
	flags.DurationVar(&options.Timeout, "timeout", 20*time.Second, "timeout per HTTP request (maximum 10m)")
	flags.IntVar(&options.Retries, "retries", 2, "additional attempts for transient failures (0 to 5)")
}
