package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"sub2api-punishment/internal/alert"
	"sub2api-punishment/internal/app"
	"sub2api-punishment/internal/config"
	"sub2api-punishment/internal/state"
	"sub2api-punishment/internal/sub2api"
)

func main() {
	cfg, err := config.LoadFromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}

	store, err := state.Open(cfg.SQLitePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}

	client, err := sub2api.NewClient(cfg.BaseURL, cfg.AdminEmail, cfg.AdminPassword, cfg.HTTPTimeout)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}

	var notifier *alert.Notifier
	if cfg.SMTPEnabled && len(cfg.AlertThresholdLevels) > 0 {
		notifier = alert.NewNotifier(alert.Config{
			Store:           store,
			UserClient:      client,
			Sender:          alert.SMTPSender{Host: cfg.SMTPHost, Port: cfg.SMTPPort, Username: cfg.SMTPUsername, Password: cfg.SMTPPassword, From: cfg.SMTPFromEmail, FromName: cfg.SMTPFromName, UseTLS: cfg.SMTPUseTLS},
			Thresholds:      cfg.AlertThresholdLevels,
			RetentionWindow: cfg.RetentionWindow,
			FromName:        cfg.SMTPFromName,
			SubjectTemplate: cfg.AlertEmailSubject,
			BodyTemplate:    cfg.AlertEmailTemplate,
			Log:             os.Stdout,
		})
	}

	runner := app.Runner{
		Config: app.Config{
			PollInterval:         cfg.PollInterval,
			LookbackWindow:       cfg.LookbackWindow,
			RetentionWindow:      cfg.RetentionWindow,
			PageSize:             cfg.PageSize,
			PenaltyEnabled:       cfg.PenaltyEnabled,
			PenaltyAmount:        cfg.PenaltyAmount,
			PenaltyCurrency:      cfg.PenaltyCurrency,
			MatchCodes:           cfg.MatchCodes,
			DryRun:               cfg.DryRun,
			AlertEnabled:         cfg.SMTPEnabled,
			AlertThresholdLevels: cfg.AlertThresholdLevels,
		},
		Client:   client,
		Store:    store,
		Notifier: notifier,
		Log:      os.Stdout,
	}

	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sub2api-punishment <daemon|once|replay|list-failed> [minutes]")
		os.Exit(2)
	}

	ctx := context.Background()
	switch os.Args[1] {
	case "daemon":
		err = runner.Daemon(ctx)
	case "once":
		var summary app.Summary
		summary, err = runner.RunOnce(ctx)
		if err == nil {
			fmt.Printf("scanned=%d penalized=%d ignored=%d retryable=%d\n", summary.Scanned, summary.Penalized, summary.Ignored, summary.Retryable)
		}
	case "replay":
		window := 30 * time.Minute
		if len(os.Args) > 2 {
			minutes, parseErr := strconv.Atoi(os.Args[2])
			if parseErr != nil || minutes <= 0 {
				fmt.Fprintln(os.Stderr, "replay minutes must be > 0")
				os.Exit(2)
			}
			window = time.Duration(minutes) * time.Minute
		}
		var summary app.Summary
		summary, err = runner.Replay(ctx, window)
		if err == nil {
			fmt.Printf("replay penalized=%d ignored=%d\n", summary.Penalized, summary.Ignored)
		}
	case "list-failed":
		var rows []state.Record
		rows, err = runner.ListFailed(ctx)
		if err == nil {
			for _, row := range rows {
				fmt.Printf("%s %s %s\n", row.PenaltyKey, row.Status, row.LastError)
			}
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: sub2api-punishment <daemon|once|replay|list-failed> [minutes]")
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}
