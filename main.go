package main

import (
	"context"
	"log"

	"github.com/kjagosz/vultr-scheduler/internal/app"
	vultrcloud "github.com/kjagosz/vultr-scheduler/internal/cloud/vultr"
	"github.com/kjagosz/vultr-scheduler/internal/config"
	metricsfac "github.com/kjagosz/vultr-scheduler/internal/metrics"
	boltstore "github.com/kjagosz/vultr-scheduler/internal/store/bolt"
	"github.com/kjagosz/vultr-scheduler/internal/ui"

	"github.com/vultr/govultr/v3"
	"golang.org/x/oauth2"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.Println("[INIT] Vultr Active Hours Scheduler starting...")

	// Load configuration from flags/env with defaults
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}

	ctx := context.Background()
	ts := (&oauth2.Config{}).TokenSource(ctx, &oauth2.Token{AccessToken: cfg.APIKey})
	client := govultr.NewClient(oauth2.NewClient(ctx, ts))
	cloud := vultrcloud.WithClient(client)

	st, err := boltstore.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()

	tmpl, e := ui.ParseTemplates()
	if e != nil {
		log.Fatalf("parse embedded templates: %v", e)
	}

	// metrics via facade
	metrics := metricsfac.New()

	application := app.NewApp(client, cfg.NTFYURL, st, tmpl, cfg.BasicUser, cfg.BasicPass, cfg.UIToken, metrics)

	// Start HTTP server and scheduler via internal/app with graceful shutdown
	if err := app.Run(ctx, cfg, cloud, st, tmpl, application, metrics, application.ForceNow, application.SchedulerTick); err != nil {
		log.Fatal(err)
	}
}
