package command

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/config"
	"github.com/cmetech/oscar-corrtest/internal/domain"
)

// watchReconnectWindow is how long runs watch keeps retrying a lost service.
var watchReconnectWindow = 10 * time.Minute

// runRunsWatch follows a service-owned run to its end (OSC-495 AC-3).
func (a *App) runRunsWatch(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("runs watch", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	output := flags.String("output", "human", "human or json")
	runID, err := parseSinglePositional(flags, args)
	if err != nil {
		return 2
	}
	if runID == "" || !validOutput(*output) {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest runs watch [--output human|json] <run-id>")
		return 2
	}
	svc, code := a.serviceOnly(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	return a.watchRun(ctx, svc, runID, *output)
}

// watchRun prints one line per status change (JSON lines with --output json),
// retries dropped connections for watchReconnectWindow, and exits with
// watchExitCode once the run is terminal.
func (a *App) watchRun(ctx context.Context, svc *serviceClient, id, output string) int {
	var last string
	var failingSince time.Time
	for {
		var run domain.Run
		err := svc.call(ctx, http.MethodGet, "/api/v1/runs/"+url.PathEscape(id), nil, &run)
		var f *apiFailure
		switch {
		case err == nil:
			failingSince = time.Time{}
			if line := string(run.Status) + string(run.Verdict) + string(run.CleanupStatus); line != last {
				last = line
				if output == "json" {
					if code := a.writeJSON(map[string]string{"id": run.ID, "status": string(run.Status), "verdict": string(run.Verdict), "cleanupStatus": string(run.CleanupStatus)}); code != 0 {
						return code
					}
				} else {
					fmt.Fprintf(a.stdout, "%s\t%s\t%s\t%s\n", run.ID, run.Status, displayEmpty(string(run.Verdict)), run.CleanupStatus)
				}
			}
			if run.Status == domain.RunCompleted || run.Status == domain.RunInterrupted {
				return watchExitCode(run)
			}
		case errors.As(err, &f) && f.status/100 == 4:
			fmt.Fprintf(a.stderr, "runs watch: %v\n", err)
			return 3
		case ctx.Err() != nil:
			fmt.Fprintf(a.stderr, "runs watch: %v\n", ctx.Err())
			return 3
		default:
			if failingSince.IsZero() {
				failingSince = time.Now()
				fmt.Fprintf(a.stderr, "runs watch: %v; reconnecting\n", err)
			} else if time.Since(failingSince) > watchReconnectWindow {
				fmt.Fprintf(a.stderr, "runs watch: service unreachable for %s: %v; the run continues in the service\n", watchReconnectWindow, err)
				return 3
			}
		}
		select {
		case <-ctx.Done():
			fmt.Fprintf(a.stderr, "runs watch: %v\n", ctx.Err())
			return 3
		case <-time.After(runPollInterval):
		}
	}
}

// watchExitCode: 0 PASS, 1 FAIL, 2 INCONCLUSIVE or SKIPPED, 3 ERROR or
// INTERRUPTED, 4 cleanup DIRTY or UNKNOWN (takes precedence).
func watchExitCode(run domain.Run) int {
	code := runExitCode(run)
	if code == 0 && run.Verdict != domain.VerdictPass {
		return 2
	}
	return code
}
