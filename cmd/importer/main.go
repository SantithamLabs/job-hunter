package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/haikoschol/job-hunter/internal/arbeitsagentur"
	"github.com/haikoschol/job-hunter/internal/config"
	"github.com/haikoschol/job-hunter/internal/database"
	"github.com/haikoschol/job-hunter/internal/jobstore"
)

func main() {
	os.Exit(run())
}

func run() int {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	importRequested := false
	fetchRequested := false
	refreshRequested := false
	var search arbeitsagentur.SearchOptions
	var refresh arbeitsagentur.RefreshOptions
	if len(os.Args) > 1 {
		if os.Args[1] == "extract" && len(os.Args) > 2 {
			return extractFiles(os.Args[2:], os.Stdout, logger)
		}
		if os.Args[1] == "fetch" {
			var err error
			search, err = parseFetch(os.Args[2:], os.Stderr)
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			if err != nil {
				logger.Error("invalid search options", "error", err.Error())
				return 1
			}
			fetchRequested = true
		} else if os.Args[1] == "refresh" {
			var err error
			refresh, err = parseRefresh(os.Args[2:], os.Stderr)
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			if err != nil {
				logger.Error("invalid refresh options", "error", err.Error())
				return 1
			}
			refreshRequested = true
		} else if os.Args[1] == "import" && len(os.Args) > 2 {
			importRequested = true
		} else {
			fmt.Fprintln(os.Stderr, "usage: importer [extract FILE.html ... | import FILE.html ... | fetch --where LOCATION ... | refresh ...]")
			if len(os.Args) == 2 && (os.Args[1] == "--help" || os.Args[1] == "-h") {
				return 0
			}
			return 1
		}
	}
	cfg, err := config.Load()
	if err != nil {
		logger.Error("invalid configuration", "error", err.Error())
		return 1
	}
	logger = slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Debug("checking database connection")
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("importer failed", "error", err.Error())
		return 1
	}
	defer pool.Close()
	if importRequested {
		return importFiles(ctx, jobstore.New(pool), os.Args[2:], os.Stdout, logger)
	}
	if fetchRequested {
		stats, err := arbeitsagentur.Import(ctx, search, jobstore.New(pool), os.Stdout, logger)
		logger.Info("import finished", "searchPages", stats.SearchPages, "fetched", stats.Fetched, "saved", stats.Saved, "failed", stats.Failed)
		if err != nil {
			logger.Error("import incomplete", "error", err.Error())
			return 1
		}
		return 0
	}
	if refreshRequested {
		stats, err := arbeitsagentur.Refresh(ctx, refresh, jobstore.New(pool), os.Stdout, logger)
		logger.Info("refresh finished", "fetched", stats.Fetched, "saved", stats.Saved, "unavailable", stats.Unavailable,
			"failed", stats.Failed, "lastSourceId", stats.LastSourceID, "hasMore", stats.HasMore)
		if err != nil {
			logger.Error("refresh incomplete", "error", err.Error())
			return 1
		}
		return 0
	}
	logger.Info("ok")
	return 0
}
