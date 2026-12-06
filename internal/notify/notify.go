// Package notify defines the Notifier interface and implements ntfy.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// Notification is a message to be sent.
type Notification struct {
	Title      string
	Body       string
	Priority   int // 1-5
	Tags       []string
	ClickURL   string
	AckURL     string
	IncidentID int64
	Severity   string
}

// Notifier sends notifications.
type Notifier interface {
	Send(ctx context.Context, n Notification) error
}

// NtfyNotifier sends notifications via a self-hosted ntfy server.
type NtfyNotifier struct {
	URL   string
	Topic string
	Token string
	log   *slog.Logger
}

// NewNtfyNotifier creates a new ntfy notifier.
func NewNtfyNotifier(url, topic, token string, log *slog.Logger) *NtfyNotifier {
	return &NtfyNotifier{URL: url, Topic: topic, Token: token, log: log}
}

// Send publishes a notification to ntfy with retries.
func (n *NtfyNotifier) Send(ctx context.Context, notif Notification) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt*attempt) * time.Second):
			}
		}
		if err := n.send(ctx, notif); err != nil {
			lastErr = err
			n.log.Warn("ntfy send failed", "attempt", attempt+1, "err", err)
			continue
		}
		return nil
	}
	return fmt.Errorf("ntfy send failed after 3 attempts: %w", lastErr)
}

type ntfyAction struct {
	Action string `json:"action"`
	Label  string `json:"label"`
	URL    string `json:"url"`
	Method string `json:"method,omitempty"`
}

type ntfyPayload struct {
	Topic    string       `json:"topic"`
	Title    string       `json:"title"`
	Message  string       `json:"message"`
	Priority int          `json:"priority"`
	Tags     []string     `json:"tags,omitempty"`
	Click    string       `json:"click,omitempty"`
	Actions  []ntfyAction `json:"actions,omitempty"`
}

func (n *NtfyNotifier) send(ctx context.Context, notif Notification) error {
	payload := ntfyPayload{
		Topic:    n.Topic,
		Title:    notif.Title,
		Message:  notif.Body,
		Priority: notif.Priority,
		Tags:     notif.Tags,
		Click:    notif.ClickURL,
	}

	if notif.AckURL != "" {
		payload.Actions = []ntfyAction{
			{
				Action: "http",
				Label:  "Ack",
				URL:    notif.AckURL,
				Method: "POST",
			},
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", n.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if n.Token != "" {
		req.Header.Set("Authorization", "Bearer "+n.Token)
	}

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("ntfy returned HTTP %d", resp.StatusCode)
	}
	return nil
}
