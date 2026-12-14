// Package notify sends alert messages to chat webhooks (Discord, Slack) and
// to plain JSON webhooks.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Channel kinds.
const (
	Discord = "discord"
	Slack   = "slack"
	Webhook = "webhook"
)

// Timeout bounds one send.
const Timeout = 10 * time.Second

// ValidKind reports whether k is a known channel kind.
func ValidKind(k string) bool { return k == Discord || k == Slack || k == Webhook }

// CheckURL accepts absolute http and https URLs only.
func CheckURL(raw string) error {
	if len(raw) > 2000 {
		return errors.New("url is longer than 2000 characters")
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("url must be an http:// or https:// address")
	}
	return nil
}

// Mask shows only where a URL points: scheme://host/… (no path, query or
// credentials, which often hold the webhook's token).
func Mask(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "…"
	}
	return u.Scheme + "://" + u.Host + "/…"
}

// Message is one alert notification.
type Message struct {
	App       string
	Rule      string
	State     string // firing, ok, or test
	Value     *float64
	Threshold float64
	Text      string // short plain text, used as the chat message
	At        time.Time
}

// Body returns the JSON request body for a channel kind.
func Body(kind string, m Message) ([]byte, error) {
	switch kind {
	case Discord:
		return json.Marshal(map[string]string{"content": m.Text, "username": "ayar"})
	case Slack:
		return json.Marshal(map[string]string{"text": m.Text})
	case Webhook:
		return json.Marshal(map[string]any{
			"app": m.App, "rule": m.Rule, "state": m.State, "value": m.Value, "threshold": m.Threshold,
			"message": m.Text, "at": m.At.UTC().Format(time.RFC3339),
		})
	}
	return nil, fmt.Errorf("unknown channel kind %q", kind)
}

var client = &http.Client{Timeout: Timeout}

// Send posts a message to a channel URL. A response outside 2xx is an error.
// Errors never contain the URL, since it usually holds a token.
func Send(ctx context.Context, kind, target string, m Message) error {
	body, err := Body(kind, m)
	if err != nil {
		return err
	}
	if err := CheckURL(target); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(target), bytes.NewReader(body))
	if err != nil {
		return errors.New("bad url")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ayar-alerts")
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("no answer within 10s")
		}
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s answered %s", map[string]string{Discord: "Discord", Slack: "Slack", Webhook: "the webhook"}[kind], resp.Status)
	}
	return nil
}
