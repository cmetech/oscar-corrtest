package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/compiler"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/notify"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	"github.com/cmetech/oscar-corrtest/internal/report"
	"github.com/cmetech/oscar-corrtest/internal/runner"
)

// executePlan runs a plan, then reports the stored result to Slack when post is set.
// Campaign child runs pass false: the campaign posts its own single line.
func (r *Runtime) executePlan(ctx context.Context, client runner.API, run domain.Run, plan compiler.Plan, snapshot runner.CapabilitySnapshot, post bool) error {
	err := runner.New(r.database, client, runner.Options{EvidenceWriter: r.evidenceWriter()}).Execute(ctx, run, plan, snapshot)
	if !post {
		return err
	}
	if stored, getErr := r.GetRun(context.WithoutCancel(ctx), run.ID); getErr == nil {
		r.notifyFinished(context.WithoutCancel(ctx), stored, plan.Scenario)
	}
	return err
}

// notifyFinished posts the run result line; a failure is only logged and never alters the run.
func (r *Runtime) notifyFinished(ctx context.Context, run domain.Run, scenario string) {
	r.postSlack(ctx, "run_id", run.ID, notify.Line(run, scenario))
}

// NotifyCampaign posts the campaign result line (engine Deps.NotifyCampaign); failures are only logged.
func (r *Runtime) NotifyCampaign(ctx context.Context, c domain.Campaign) {
	r.postSlack(ctx, "campaign_id", c.ID, notify.CampaignLine(c))
}

func (r *Runtime) postSlack(ctx context.Context, idKey, id, line string) {
	reference := strings.TrimSpace(r.getenv(notify.WebhookEnv))
	if reference == "" {
		return
	}
	kind, name, ok := strings.Cut(reference, ":")
	if !ok || name == "" {
		r.logger.Warn("slack notification failed", idKey, id, "error", "webhook reference must be env:NAME, file:PATH or systemd:NAME")
		return
	}
	webhook, err := oscar.ResolveCredential(domain.CredentialRef{Kind: domain.CredentialKind(kind), Reference: name}, r.getenv)
	if err == nil {
		postCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		err = notify.Post(postCtx, &http.Client{Timeout: 10 * time.Second}, webhook, line)
	}
	if err != nil {
		r.logger.Warn("slack notification failed", idKey, id, "error", err.Error())
	}
}

// ExportRunHTML writes a self-contained HTML report for a completed run. Existing files are never overwritten.
func (r *Runtime) ExportRunHTML(ctx context.Context, runID, destination string) error {
	run, err := r.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if run.Status != domain.RunCompleted {
		return fmt.Errorf("run is not eligible for export")
	}
	var plan struct {
		Scenario string `json:"scenario"`
	}
	_ = json.Unmarshal(run.CompiledPlanJSON, &plan)
	page, err := report.HTML(run, plan.Scenario)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- operator-chosen destination.
	if err != nil {
		return err
	}
	if _, err := file.Write(page); err != nil {
		_ = file.Close() // the write error is the one worth returning
		return err
	}
	return file.Close()
}
