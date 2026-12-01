// Package config loads puzzlecafe-backend settings from the environment.
package config

import (
	"crypto/rand"
	"errors"
	"log/slog"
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

	// SigningKey signs the links in emails (unsubscribe, make notes) and the stickynotes connect step's state. Required
	// unless the site is on localhost, where a random one is made at start.
	SigningKey []byte
	// PostalAddress goes in every morning email's footer, as mail rules require; without it no morning email is sent.
	PostalAddress string

	// Topic of the day: Gemini writes each topic from one Wikipedia article and checks it against that article.
	// Without a key no topics are written. GeminiModels are tried in order (free-tier models are often overloaded and
	// Google retires them). The URLs are the APIs' bases, which tests point at stubs.
	GeminiAPIKey string
	GeminiModels []string
	GeminiURL    string
	WikipediaURL string
	CommonsURL   string

	// stickynotes: where its consent page and API live, and the secret it gave puzzlecafe. Without the secret,
	// connecting stickynotes is off.
	StickynotesSiteURL string
	StickynotesAPIURL  string
	StickynotesSecret  string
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
		SigningKey:         []byte(os.Getenv("SIGNING_KEY")),
		PostalAddress:      strings.TrimSpace(os.Getenv("POSTAL_ADDRESS")),
		GeminiAPIKey:       os.Getenv("GEMINI_API_KEY"),
		GeminiModels:       splitList(os.Getenv("GEMINI_MODELS")),
		GeminiURL:          "https://generativelanguage.googleapis.com/v1beta/models/",
		WikipediaURL:       "https://en.wikipedia.org/w/api.php",
		CommonsURL:         "https://commons.wikimedia.org/w/api.php",
		StickynotesSiteURL: or(os.Getenv("STICKYNOTES_SITE_URL"), "https://www.stickynotes.in"),
		StickynotesAPIURL:  or(os.Getenv("STICKYNOTES_API_URL"), "https://stickynotes-backend-production.up.railway.app"),
		StickynotesSecret:  os.Getenv("STICKYNOTES_CLIENT_SECRET"),
	}
	if cfg.Port == "" {
		cfg.Port = "8080"
	}
	if len(cfg.GeminiModels) == 0 {
		cfg.GeminiModels = []string{"gemini-3.8-flash", "gemini-3.5-flash-lite"} // as stickynotes-backend
	}

	site, err := url.Parse(cfg.SiteURL)
	switch {
	case cfg.DatabaseURL == "":
		return nil, errors.New("DATABASE_URL is required")
	case err != nil || (site.Scheme != "http" && site.Scheme != "https") || site.Host == "" || cfg.SiteURL != site.Scheme+"://"+site.Host:
		return nil, errors.New("SITE_URL must be the site's origin with no path, like https://puzzlecafe.in")
	case !local(site) && (cfg.ResendAPIKey == "" || cfg.EmailFrom == ""):
		return nil, errors.New("RESEND_API_KEY and EMAIL_FROM are required unless SITE_URL is on localhost")
	case !local(site) && len(cfg.SigningKey) < 32:
		return nil, errors.New("SIGNING_KEY of at least 32 characters is required unless SITE_URL is on localhost")
	}
	if len(cfg.SigningKey) < 32 {
		slog.Warn("no SIGNING_KEY: a random one for this run, so links in emails stop working at restart")
		cfg.SigningKey = []byte(rand.Text() + rand.Text())
	}
	return cfg, nil
}

func local(site *url.URL) bool {
	return site.Scheme == "http" && site.Hostname() == "localhost"
}

func or(s, fallback string) string {
	if s = strings.TrimRight(strings.TrimSpace(s), "/"); s != "" {
		return s
	}
	return fallback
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
