// Package notify posts run results to a Slack incoming webhook. The webhook URL is
// a secret: it is never logged, stored or included in errors.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/report"
)

// WebhookEnv names the credential reference (env:NAME, file:PATH or systemd:NAME) for the webhook URL.
const WebhookEnv = "OSCAR_CORRTEST_SLACK_WEBHOOK_REF"

// Line is the one-line run result.
func Line(run domain.Run, scenario string) string {
	if scenario == "" {
		scenario = "unknown scenario"
	}
	outcome := string(run.Verdict)
	if outcome == "" {
		outcome = string(run.Status)
	}
	var start, end time.Time
	if run.StartedAt != nil {
		start = *run.StartedAt
	}
	if run.EndedAt != nil {
		end = *run.EndedAt
	}
	duration := report.Duration(start, end)
	if duration == "unknown" {
		duration = "unknown duration"
	}
	return fmt.Sprintf("CorrTest run %s (%s): %s in %s", run.ID, scenario, outcome, duration)
}

// Post sends text to the webhook. Errors carry only the status or transport cause.
func Post(ctx context.Context, client *http.Client, webhook, text string) error {
	body, _ := json.Marshal(map[string]string{"text": text})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, webhook, bytes.NewReader(body))
	if err != nil {
		return errors.New("slack webhook URL is invalid")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // url.Error embeds the secret URL
		}
		return fmt.Errorf("slack post failed: %s", redact(err.Error(), webhook))
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		return fmt.Errorf("slack post failed: HTTP %d", response.StatusCode)
	}
	return nil
}

func redact(message, webhook string) string {
	if parsed, err := url.Parse(webhook); err == nil && parsed.Host != "" {
		message = strings.ReplaceAll(message, parsed.Host, "<webhook>")
	}
	return message
}

// CampaignLine is the one-line campaign result.
func CampaignLine(c domain.Campaign) string {
	scenario := c.ScenarioID
	if scenario == "" {
		scenario = "unknown scenario"
	}
	outcome := string(c.Verdict)
	if outcome == "" {
		outcome = string(c.Status)
	}
	duration := report.Duration(c.StartedAt, c.EndedAt)
	if duration == "unknown" {
		duration = "unknown duration"
	}
	return fmt.Sprintf("CorrTest campaign %s (%s): %s in %s", c.ID, scenario, outcome, duration)
}
