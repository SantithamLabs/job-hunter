package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/haikoschol/job-hunter/internal/arbeitsagentur"
)

func parseRefresh(args []string, output io.Writer) (arbeitsagentur.RefreshOptions, error) {
	options := arbeitsagentur.RefreshOptions{}
	flags := flag.NewFlagSet("refresh", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.Usage = func() {
		_, _ = fmt.Fprintln(output, "usage: importer refresh [--limit N] [--after-id SOURCE_ID] [options]")
		_, _ = fmt.Fprintln(output, "Rechecks known Arbeitsagentur detail pages, including unavailable postings, outside the search window.")
		flags.PrintDefaults()
	}
	flags.IntVar(&options.Limit, "limit", 10, "maximum known postings attempted (1 to 10000)")
	flags.Int64Var(&options.AfterID, "after-id", 0, "continue after this sourceId; advance only after a successful batch")
	requestFlags(flags, &options.RequestOptions)
	if err := flags.Parse(args); err != nil {
		return options, err
	}
	if flags.NArg() != 0 {
		return options, errors.New("unexpected positional arguments")
	}
	return options, options.Validate()
}
