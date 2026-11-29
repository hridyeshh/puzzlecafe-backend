// Package config loads puzzlecafe-backend settings from the environment.
package config

import (
	"errors"
	"net/url"
	"os"
	"strings"

	"github.com/joho/godotenv"
)

// Config holds runtime settings.
type Config struct {
	Port        string
	DatabaseURL string
	// SiteURL is the site's origin (scheme://host[:port]): sign-in links point at it, and it is the one origin
	// trusted to send cross-site writes (through Vercel's rewrite).
	SiteURL string
	// GoogleClientIDs is the allowlist for the `aud` claim of Google ID tokens.
	GoogleClientIDs []string
	// GoogleTokenInfoURL is Google's ID-token check endpoint; tests point it at a stub.
	GoogleTokenInfoURL string
	// Resend sends the sign-in emails; ResendURL is its API's base, which tests point at a stub. Without a key
	// (allowed only when the site is on localhost) the links go to the log instead.
	ResendAPIKey string
	ResendURL    string
	EmailFrom    string
}

// Load reads the environment (falling back to .env in dev) and validates it.
func Load() (*Config, error) {
	_ = godotenv.Load() // optional; real environment variables win

	cfg := &Config{
		Port:               os.Getenv("PORT"),
		DatabaseURL:        os.Getenv("DATABASE_URL"),
		SiteURL:            os.Getenv("SITE_URL"),
		GoogleClientIDs:    splitList(os.Getenv("GOOGLE_CLIENT_IDS")),
		GoogleTokenInfoURL: "https://oauth2.googleapis.com/tokeninfo",
		ResendAPIKey:       os.Getenv("RESEND_API_KEY"),
		ResendURL:          "https://api.resend.com",
		EmailFrom:          os.Getenv("EMAIL_FROM"),
	}
	if cfg.Port == "" {
		cfg.Port = "8080"
	}

	site, err := url.Parse(cfg.SiteURL)
	switch {
	case cfg.DatabaseURL == "":
		return nil, errors.New("DATABASE_URL is required")
	case err != nil || (site.Scheme != "http" && site.Scheme != "https") || site.Host == "" || cfg.SiteURL != site.Scheme+"://"+site.Host:
		return nil, errors.New("SITE_URL must be the site's origin with no path, like https://puzzlecafe.in")
	case !(site.Scheme == "http" && site.Hostname() == "localhost") && (cfg.ResendAPIKey == "" || cfg.EmailFrom == ""):
		return nil, errors.New("RESEND_API_KEY and EMAIL_FROM are required unless SITE_URL is on localhost")
	}
	return cfg, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
