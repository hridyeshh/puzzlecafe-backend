// Package resend sends email through Resend's API: the sign-in links and the morning topic.
package resend

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/hridyeshh/puzzlecafe-backend/internal/config"
)

// Message is one email. Headers are extra ones (List-Unsubscribe).
type Message struct {
	To, Subject, HTML, Text string
	Headers                 map[string]string
}

// Send sends m from EMAIL_FROM. The caller checks that a key is set.
func Send(ctx context.Context, cfg *config.Config, m Message) error {
	body, err := json.Marshal(map[string]any{
		"from": cfg.EmailFrom, "to": m.To, "subject": m.Subject, "html": m.HTML, "text": m.Text, "headers": m.Headers,
	})
	if err != nil {
		return fmt.Errorf("encode email: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.ResendURL+"/emails", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+cfg.ResendAPIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("call resend: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("resend status %d", resp.StatusCode) // not the body: it may quote the address
	}
	return nil
}
