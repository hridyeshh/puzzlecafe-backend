package config

import "testing"

func TestLoad(t *testing.T) {
	const db = "postgres://localhost/puzzlecafe"
	cases := []struct {
		name, db, site, key, from string
		ok                        bool
	}{
		{"no database", "", "http://localhost:5173", "", "", false},
		{"no site", db, "", "", "", false},
		{"a path on the site", db, "https://puzzlecafe.in/app", "k", "f", false},
		{"a trailing slash", db, "https://puzzlecafe.in/", "k", "f", false},
		{"public without Resend", db, "https://puzzlecafe.in", "", "", false},
		{"a host that only starts with localhost", db, "http://localhost.evil.example", "", "", false},
		{"localhost without Resend", db, "http://localhost:5173", "", "", true},
		{"public without a signing key", db, "https://puzzlecafe.in", "k", "puzzlecafe <signin@mail.puzzlecafe.in>", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", c.db)
			t.Setenv("SITE_URL", c.site)
			t.Setenv("RESEND_API_KEY", c.key)
			t.Setenv("EMAIL_FROM", c.from)
			t.Setenv("SIGNING_KEY", "")
			if _, err := Load(); (err == nil) != c.ok {
				t.Fatalf("Load() error = %v, want ok = %v", err, c.ok)
			}
		})
	}
	t.Setenv("DATABASE_URL", db)
	t.Setenv("SITE_URL", "https://puzzlecafe.in")
	t.Setenv("RESEND_API_KEY", "k")
	t.Setenv("EMAIL_FROM", "puzzlecafe <signin@mail.puzzlecafe.in>")
	t.Setenv("SIGNING_KEY", "0123456789abcdef0123456789abcdef")
	if _, err := Load(); err != nil {
		t.Fatalf("public with Resend and a signing key: %v", err)
	}
}
