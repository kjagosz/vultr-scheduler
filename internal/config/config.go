package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

// Config holds application configuration loaded from flags and environment.
type Config struct {
	APIKey    string
	Addr      string
	DBPath    string
	NTFYURL   string
	BasicUser string
	BasicPass string
	UIToken   string
}

// Load parses flags and environment variables.
// Precedence: flags > env > defaults.
// Environment variables use the following names:
//
//	VULTR_API_KEY, NTFY_URL, BASIC_USER, BASIC_PASS, SCHEDULER_DB, ADDR
func Load() (*Config, error) {
	// Defaults
	v := viper.New()
	v.SetDefault("addr", ":8080")
	v.SetDefault("scheduler_db", "scheduler.db")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	v.AutomaticEnv()

	// Flags
	fs := pflag.NewFlagSet("vultr-scheduler", pflag.ContinueOnError)
	fs.String("addr", v.GetString("addr"), "HTTP listen address, e.g. :8080")
	fs.String("db", v.GetString("scheduler_db"), "Path to BoltDB file")
	fs.String("api-key", v.GetString("vultr_api_key"), "Vultr API key (or set VULTR_API_KEY)")
	fs.String("ntfy-url", v.GetString("ntfy_url"), "ntfy topic URL for notifications")
	fs.String("basic-user", v.GetString("basic_user"), "Basic auth user (optional)")
	fs.String("basic-pass", v.GetString("basic_pass"), "Basic auth password (optional)")
	// Use os.Args[1:] to avoid parsing the program name
	if err := fs.Parse(os.Args[1:]); err != nil {
		return nil, err
	}
	if err := v.BindPFlags(fs); err != nil {
		return nil, err
	}

	cfg := &Config{
		APIKey:    pick(v.GetString("api_key"), v.GetString("vultr_api_key")),
		Addr:      pick(v.GetString("addr"), ":8080"),
		DBPath:    pick(v.GetString("db"), v.GetString("scheduler_db")),
		NTFYURL:   v.GetString("ntfy_url"),
		BasicUser: v.GetString("basic_user"),
		BasicPass: v.GetString("basic_pass"),
	}
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("VULTR_API_KEY env var or --api-key flag is required")
	}
	if cfg.DBPath == "" {
		cfg.DBPath = "scheduler.db"
	}
	return cfg, nil
}

// small helper like in main
func pick(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
