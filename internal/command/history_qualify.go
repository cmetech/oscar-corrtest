package command

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"regexp"
	"time"
)

func (a *App) runHistoryQualify(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(a.stderr, "history-qualify requires plan, fanin-plan, guard-plan, run, observe or report")
		return 2
	}
	command := args[0]
	fs := flag.NewFlagSet("history-qualify "+command, flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	var planPath, directory, output, target, runID, startText, endpoint, keyEnv, defaults, host, caFile, fixtureCompletion string
	var external, ageHot bool
	var repeats, spacing, validity, settle, fanInKeys int
	switch command {
	case "plan", "fanin-plan", "guard-plan":
		fs.StringVar(&runID, "run-id", "", "Unique synthetic run identity")
		fs.StringVar(&target, "target", "", "Isolated target identity")
		fs.StringVar(&startText, "start", "", "RFC3339 start, default now plus 30 seconds")
		fs.StringVar(&output, "output", "", "New private plan file")
		if command == "fanin-plan" {
			fs.BoolVar(&ageHot, "age-hot-receipts", false, "Fixed operator hold to age calibrated open History rows")
			fs.IntVar(&fanInKeys, "hot-keys", 1, "Fan-in hot History keys (1–16)")
		}
		if command != "guard-plan" {
			fs.IntVar(&repeats, "repeats", 3, "Fresh compatible pairs; fanin-plan measured rounds (1–32)")
		}
		if command == "plan" {
			fs.IntVar(&spacing, "spacing-seconds", 90, "Offer spacing")
			fs.IntVar(&validity, "validity-seconds", 60, "Source validity")
		}
	case "run", "observe":
		fs.StringVar(&directory, "directory", "", "Private evidence directory")
		fs.StringVar(&target, "confirm-isolated-target", "", "Explicit isolated target acknowledgement")
		fs.StringVar(&defaults, "mysql-defaults-file", "", "Operator-owned private MySQL read-only credentials file")
		fs.StringVar(&host, "expected-db-host", "", "Expected database hostname")
		if command == "run" {
			fs.StringVar(&fixtureCompletion, "fixture-completion", "", "Private operator completion path, required only for aged fan-in")
			fs.StringVar(&planPath, "plan", "", "Generated private plan file")
			fs.StringVar(&endpoint, "webhook-url", "", "Pinned ordinary webhook URL")
			fs.StringVar(&caFile, "ca-file", "", "Additional trusted CA for verified HTTPS")
			fs.StringVar(&keyEnv, "api-key-env", "", "Environment variable containing webhook key")
			fs.BoolVar(&external, "external-cleanup", false, "Accept responsibility for normal operator cleanup")
			fs.IntVar(&settle, "settle-seconds", 30, "Final observation interval")
		}
	case "report":
		fs.StringVar(&directory, "directory", "", "Existing private evidence directory")
		fs.StringVar(&output, "output", "", "New CorrTest evidence ZIP")
	default:
		fmt.Fprintln(a.stderr, "unknown history-qualify command")
		return 2
	}
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return 2
	}
	fail := func(err error, code int) int { fmt.Fprintln(a.stderr, err); return code }
	emit := func(v any) { _ = json.NewEncoder(a.stdout).Encode(v) }
	if command == "plan" || command == "fanin-plan" || command == "guard-plan" {
		if output == "" || target == "" || runID == "" {
			return fail(fmt.Errorf("run-id, target and output required"), 2)
		}
		start := time.Now().Add(30 * time.Second)
		if startText != "" {
			parsed, err := time.Parse(time.RFC3339, startText)
			if err != nil {
				return fail(fmt.Errorf("invalid start time"), 2)
			}
			start = parsed
		}
		p, err := historyqual.Compile(runID, target, start, repeats, spacing, validity)
		if command == "guard-plan" {
			p, err = historyqual.CompileGuards(runID, target, start)
		}
		if command == "fanin-plan" {
			p, err = historyqual.CompileFanIn(runID, target, start, fanInKeys, repeats)
			if ageHot {
				p, err = historyqual.CompileAgedFanIn(runID, target, start, fanInKeys, repeats)
			}
		}
		if err != nil {
			return fail(err, 2)
		}
		if err := historyqual.WritePlan(output, p); err != nil {
			return fail(err, 2)
		}
		emit(p)
		return 0
	}
	if directory == "" {
		return fail(fmt.Errorf("directory required"), 2)
	}
	if command == "report" {
		if output == "" {
			return fail(fmt.Errorf("output required"), 2)
		}
		report, bundle, err := historyqual.ExportQualification(ctx, directory, output, a.info.Version)
		if err != nil {
			return fail(err, 3)
		}
		emit(struct {
			Report historyqual.Report `json:"report"`
			Bundle any                `json:"bundle"`
		}{report, bundle})
		return historyQualificationExit(report)
	}
	if target == "" || defaults == "" || host == "" {
		return fail(fmt.Errorf("target acknowledgement, private MySQL defaults and expected database host required"), 2)
	}
	if command == "run" && (!external || planPath == "" || endpoint == "" || !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(keyEnv)) {
		return fail(fmt.Errorf("plan, webhook URL, API key environment reference and external-cleanup acknowledgement required"), 2)
	}
	collector, err := historyqual.NewCollector(historyqual.CollectorOptions{DefaultsFile: defaults, ExpectedHost: host})
	if err != nil {
		return fail(err, 2)
	}
	if command == "observe" {
		report, err := historyqual.ObserveQualification(ctx, directory, target, collector)
		if err != nil {
			return fail(err, 3)
		}
		emit(report)
		return historyQualificationExit(report)
	}
	p, err := historyqual.ReadPlan(planPath)
	if err != nil {
		return fail(err, 2)
	}
	input, err := historyqual.NewIngressWithCA(endpoint, a.getenv(keyEnv), caFile)
	if err != nil {
		return fail(err, 2)
	}
	runErr := historyqual.RunQualification(ctx, historyqual.RunOptions{Plan: p, Directory: directory, FixtureCompletionPath: fixtureCompletion, ConfirmTarget: target, ExternalCleanup: external, Input: input, Observer: collector, Settle: time.Duration(settle) * time.Second})
	actual, entries, readErr := historyqual.ReadLedger(directory)
	report := historyqual.EvaluateLedger(actual, entries, readErr)
	emit(report)
	if runErr != nil {
		return fail(runErr, 3)
	}
	return historyQualificationExit(report)
}

func historyQualificationExit(report historyqual.Report) int {
	if report.Verdict == "FAIL" {
		return 1
	}
	if !report.EvidenceValid || report.Verdict != "PASS" {
		return 3
	}
	if report.Cleanup.Status != "CLEAN" && report.Cleanup.Status != "NOT_REQUIRED" {
		return 4
	}
	return 0
}
