package command

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/config"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/evidence"
	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"
)

const outputAPIVersion = "corrtest.oscar/v1alpha1"

type retentionRuntime interface {
	PreviewRetention(context.Context, time.Time) ([]domain.Run, error)
	ApplyRetention(context.Context, time.Time) ([]string, error)
}

func (a *App) runRetention(ctx context.Context, args []string) int {
	if len(args) == 0 || (args[0] != "preview" && args[0] != "apply") {
		message := "missing retention action"
		if len(args) > 0 {
			message = fmt.Sprintf("unknown retention action %q", args[0])
		}
		return a.commandUsageError("retention", message)
	}
	action := args[0]
	flags := flag.NewFlagSet("retention "+action, flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	cutoffValue := flags.String("before", "", "delete only eligible runs created before this RFC3339 time")
	yes := flags.Bool("yes", false, "confirm retention deletion")
	output := flags.String("output", "human", "human or json")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 || *cutoffValue == "" || !validOutput(*output) || (action == "apply" && !*yes) || (action == "preview" && *yes) {
		fmt.Fprintln(a.stderr, "retention apply requires --yes; preview does not accept it")
		return 2
	}
	cutoff, err := time.Parse(time.RFC3339, *cutoffValue)
	if err != nil {
		fmt.Fprintln(a.stderr, "retention cutoff must be RFC3339")
		return 2
	}
	application, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer application.Close()
	retention, ok := application.(retentionRuntime)
	if !ok {
		fmt.Fprintln(a.stderr, "retention is unavailable")
		return 1
	}
	if action == "preview" {
		runs, err := retention.PreviewRetention(ctx, cutoff.UTC())
		if err != nil {
			fmt.Fprintf(a.stderr, "retention preview: %v\n", err)
			return 1
		}
		if *output == "json" {
			return a.writeJSON(runs)
		}
		fmt.Fprintf(a.stdout, "%d cleanup-safe terminal runs are eligible\n", len(runs))
		for _, run := range runs {
			fmt.Fprintln(a.stdout, run.ID)
		}
		return 0
	}
	deleted, err := retention.ApplyRetention(ctx, cutoff.UTC())
	if err != nil {
		fmt.Fprintf(a.stderr, "retention apply: %v\n", err)
		return 1
	}
	if *output == "json" {
		return a.writeJSON(deleted)
	}
	fmt.Fprintf(a.stdout, "Deleted %d cleanup-safe terminal runs\n", len(deleted))
	return 0
}

func (a *App) runTarget(ctx context.Context, args []string) int {
	if len(args) == 0 {
		return a.commandUsageError("target", "missing target action")
	}
	switch args[0] {
	case "add":
		return a.runTargetAdd(ctx, args[1:])
	case "list":
		return a.runTargetList(ctx, args[1:])
	default:
		return a.commandUsageError("target", fmt.Sprintf("unknown target action %q", args[0]))
	}
}

type doctorRuntime interface {
	Doctor(context.Context, string, string) (appruntime.Diagnostic, error)
}

func (a *App) runDoctor(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	target := flags.String("target", "", "target ID")
	mode := flags.String("pipeline-mode", "", pipelineModeValues)
	output := flags.String("output", "human", "human or json")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 || *target == "" || !validPipelineMode(*mode) || !validOutput(*output) {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest doctor --target <id> --pipeline-mode <mode> [--output human|json]")
		return 2
	}
	runtime, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer runtime.Close()
	doctor, ok := runtime.(doctorRuntime)
	if !ok {
		fmt.Fprintln(a.stderr, "target diagnostics are unavailable")
		return 1
	}
	result, err := doctor.Doctor(ctx, *target, *mode)
	if err != nil {
		fmt.Fprintf(a.stderr, "doctor: %v\n", err)
		return 3
	}
	if *output == "json" {
		if code := a.writeJSON(result); code != 0 {
			return code
		}
	} else {
		fmt.Fprintf(a.stdout, "Target: %s\nInput path: alert-engine (direct doctor; receiver readiness not tested)\nRule validation: %t\nReserved labels survived: %t\nCompatible: %t\n", result.TargetID, result.RuleValidation, result.Compatible, result.Compatible)
		if result.Detail != "" {
			fmt.Fprintf(a.stdout, "Detail: %s\n", result.Detail)
		}
		if check := result.TicketBackend; check != nil {
			fmt.Fprintf(a.stdout, "Ticket backend (%s): reachable=%t can-read-cases=%t\n", check.Kind, check.Reachable, check.CanReadCases)
			if check.Detail != "" {
				fmt.Fprintf(a.stdout, "Ticket backend detail: %s\n", check.Detail)
			}
		}
	}
	if !result.Compatible {
		return 2
	}
	return 0
}

func (a *App) runTargetAdd(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("target add", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	name := flags.String("name", "", "target display name")
	baseURL := flags.String("url", "", "OSCAR base URL")
	apiProfile := flags.String("api-profile", "public-v1", "OSCAR API profile")
	credentialEnv := flags.String("credential-env", "", "environment credential reference")
	credentialFile := flags.String("credential-file", "", "mounted file credential reference")
	credentialSystemd := flags.String("credential-systemd", "", "systemd credential reference")
	caFile := flags.String("ca-file", "", "custom CA file")
	insecure := flags.Bool("insecure", false, "disable TLS verification for this target")
	disposable := flags.Bool("disposable", false, "CorrTest may change this OSCAR's global settings and reset it")
	receiverURL := flags.String("receiver-url", "", "ordinary webhook full profile endpoint (optional)")
	receiverEnv := flags.String("receiver-credential-env", "", "receiver environment credential reference")
	receiverFile := flags.String("receiver-credential-file", "", "receiver mounted credential reference")
	receiverSystemd := flags.String("receiver-credential-systemd", "", "receiver systemd credential reference")
	receiverCA := flags.String("receiver-ca-file", "", "receiver custom CA path")
	receiverInsecure := flags.Bool("receiver-insecure", false, "disable receiver TLS verification")
	receiverValidity := flags.Int("receiver-validity-seconds", 0, "explicit native firing validity, 60–3600 seconds")
	ticketKind := flags.String("ticket-backend", "", "ticket backend kind (elastic)")
	ticketURL := flags.String("ticket-url", "", "ticket backend base URL (Kibana)")
	ticketEnv := flags.String("ticket-credential-env", "", "ticket backend environment credential reference")
	ticketFile := flags.String("ticket-credential-file", "", "ticket backend mounted credential reference")
	ticketSystemd := flags.String("ticket-credential-systemd", "", "ticket backend systemd credential reference")
	ticketCA := flags.String("ticket-ca-file", "", "ticket backend custom CA path")
	ticketInsecure := flags.Bool("ticket-insecure", false, "disable ticket backend TLS verification")
	output := flags.String("output", "human", "human or json")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 || !validOutput(*output) {
		fmt.Fprintln(a.stderr, "target add accepts flags only and --output human|json")
		return 2
	}
	credential := domain.CredentialRef{}
	count := 0
	for _, candidate := range []struct {
		kind  domain.CredentialKind
		value string
	}{{domain.CredentialEnvironment, *credentialEnv}, {domain.CredentialFile, *credentialFile}, {domain.CredentialSystemd, *credentialSystemd}} {
		if candidate.value != "" {
			count++
			credential = domain.CredentialRef{Kind: candidate.kind, Reference: candidate.value}
		}
	}
	if count > 1 {
		fmt.Fprintln(a.stderr, "target add accepts at most one credential reference")
		return 2
	}
	var receiver *domain.OrdinaryWebhookBinding
	if *receiverURL != "" || *receiverEnv != "" || *receiverFile != "" || *receiverSystemd != "" || *receiverCA != "" || *receiverInsecure || *receiverValidity != 0 {
		receiver = &domain.OrdinaryWebhookBinding{Endpoint: *receiverURL, ValiditySeconds: *receiverValidity, TLS: domain.TLSPolicy{Insecure: *receiverInsecure, CAPath: *receiverCA}}
		n := 0
		for _, candidate := range []struct {
			kind  domain.CredentialKind
			value string
		}{{domain.CredentialEnvironment, *receiverEnv}, {domain.CredentialFile, *receiverFile}, {domain.CredentialSystemd, *receiverSystemd}} {
			if candidate.value != "" {
				n++
				receiver.Credential = domain.CredentialRef{Kind: candidate.kind, Reference: candidate.value}
			}
		}
		if n != 1 {
			fmt.Fprintln(a.stderr, "ordinary receiver requires exactly one credential reference")
			return 2
		}
		if err := receiver.Validate(); err != nil {
			fmt.Fprintln(a.stderr, err)
			return 2
		}
	}
	var ticketBackend *domain.TicketBackendBinding
	if *ticketKind != "" || *ticketURL != "" || *ticketEnv != "" || *ticketFile != "" || *ticketSystemd != "" || *ticketCA != "" || *ticketInsecure {
		ticketBackend = &domain.TicketBackendBinding{Kind: *ticketKind, URL: *ticketURL, TLS: domain.TLSPolicy{Insecure: *ticketInsecure, CAPath: *ticketCA}}
		n := 0
		for _, candidate := range []struct {
			kind  domain.CredentialKind
			value string
		}{{domain.CredentialEnvironment, *ticketEnv}, {domain.CredentialFile, *ticketFile}, {domain.CredentialSystemd, *ticketSystemd}} {
			if candidate.value != "" {
				n++
				ticketBackend.Credential = domain.CredentialRef{Kind: candidate.kind, Reference: candidate.value}
			}
		}
		if n != 1 {
			fmt.Fprintln(a.stderr, "ticket backend requires exactly one credential reference")
			return 2
		}
		if err := ticketBackend.Validate(); err != nil {
			fmt.Fprintln(a.stderr, err)
			return 2
		}
	}
	runtime, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer runtime.Close()
	target, err := runtime.CreateTarget(ctx, domain.TargetInput{
		TicketBackend: ticketBackend,
		DisplayName:   *name, BaseURL: *baseURL, APIProfile: *apiProfile, OrdinaryWebhook: receiver,
		TLS: domain.TLSPolicy{Insecure: *insecure, CAPath: *caFile}, Credential: credential, Disposable: *disposable,
	})
	if err != nil {
		fmt.Fprintf(a.stderr, "target add: %v\n", err)
		return 1
	}
	if *output == "json" {
		return a.writeJSON(target)
	}
	fmt.Fprintf(a.stdout, "Target %s added (%s)\n", target.DisplayName, target.ID)
	return 0
}

func (a *App) runTargetList(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("target list", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	output := flags.String("output", "human", "human or json")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 || !validOutput(*output) {
		return 2
	}
	runtime, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer runtime.Close()
	targets, err := runtime.ListTargets(ctx)
	if err != nil {
		fmt.Fprintf(a.stderr, "target list: %v\n", err)
		return 1
	}
	if *output == "json" {
		return a.writeJSON(targets)
	}
	if len(targets) == 0 {
		fmt.Fprintln(a.stdout, "No targets configured")
		return 0
	}
	for _, target := range targets {
		fmt.Fprintf(a.stdout, "%s\t%s\t%s\n", target.ID, target.DisplayName, target.BaseURL)
	}
	return 0
}

func (a *App) runRuns(ctx context.Context, args []string) int {
	if len(args) == 0 {
		return a.commandUsageError("runs", "missing runs action")
	}
	switch args[0] {
	case "list":
		return a.runRunsList(ctx, args[1:])
	case "show":
		return a.runRunsShow(ctx, args[1:])
	case "delete":
		return a.runRunsDelete(ctx, args[1:])
	case "stop":
		return a.runRunsStop(ctx, args[1:])
	case "watch":
		return a.runRunsWatch(ctx, args[1:])
	default:
		return a.commandUsageError("runs", fmt.Sprintf("unknown runs action %q", args[0]))
	}
}

type runDeletionRuntime interface {
	DeleteRun(context.Context, string) error
}

func (a *App) runRunsDelete(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("runs delete", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	yes := flags.Bool("yes", false, "confirm exact run deletion")
	runID, err := parseSinglePositional(flags, args)
	if err != nil {
		return 2
	}
	if runID == "" || !*yes {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest runs delete <exact-run-id> --yes")
		return 2
	}
	runtime, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer runtime.Close()
	deletion, ok := runtime.(runDeletionRuntime)
	if !ok {
		fmt.Fprintln(a.stderr, "run deletion is unavailable")
		return 1
	}
	if err := deletion.DeleteRun(ctx, runID); err != nil {
		fmt.Fprintf(a.stderr, "runs delete: %v\n", err)
		return 1
	}
	fmt.Fprintf(a.stdout, "Deleted run %s and its verified local evidence\n", runID)
	return 0
}

// runRunsStop asks the service, which owns every active run, to stop one; the
// run then cleans up and reports its final cleanup status (AC-3).
func (a *App) runRunsStop(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("runs stop", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	output := flags.String("output", "human", "human or json")
	runID, err := parseSinglePositional(flags, args)
	if err != nil {
		return 2
	}
	if runID == "" || !validOutput(*output) {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest runs stop [--output human|json] <run-id>")
		return 2
	}
	svc, code := a.serviceOnly(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	var run domain.Run
	if err := svc.call(ctx, http.MethodPost, "/api/v1/runs/"+url.PathEscape(runID)+"/stop", map[string]string{}, &run); err != nil {
		fmt.Fprintf(a.stderr, "runs stop: %v\n", err)
		return 1
	}
	if *output == "json" {
		return a.writeJSON(run)
	}
	fmt.Fprintf(a.stdout, "Stop requested for %s: status %s, cleanup %s; 'runs show %s' reports when cleanup completes\n", run.ID, run.Status, run.CleanupStatus, run.ID)
	return 0
}

func (a *App) runRunsList(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("runs list", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	target := flags.String("target", "", "target ID")
	status := flags.String("status", "", "run status")
	verdict := flags.String("verdict", "", "run verdict")
	cleanup := flags.String("cleanup", "", "cleanup status")
	pattern := flags.String("pattern", "", "correlation pattern")
	output := flags.String("output", "human", "human or json")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	filter := domain.RunFilter{TargetID: *target, Status: domain.RunStatus(*status), Verdict: domain.Verdict(*verdict), CleanupStatus: domain.CleanupStatus(*cleanup), Pattern: *pattern}
	if flags.NArg() != 0 || !validOutput(*output) || (filter.Status != "" && !filter.Status.Valid()) ||
		(filter.Verdict != "" && !filter.Verdict.Valid()) || (filter.CleanupStatus != "" && !filter.CleanupStatus.Valid()) {
		fmt.Fprintln(a.stderr, "runs list contains an invalid filter or output format")
		return 2
	}
	runtime, svc, code := a.openOrService(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	var runs []domain.Run
	var err error
	if svc != nil {
		q := url.Values{}
		for k, v := range map[string]string{"target": filter.TargetID, "status": string(filter.Status), "verdict": string(filter.Verdict), "cleanup": string(filter.CleanupStatus), "pattern": filter.Pattern} {
			if v != "" {
				q.Set(k, v)
			}
		}
		err = svc.call(ctx, http.MethodGet, "/api/v1/runs?"+q.Encode(), nil, &runs)
	} else {
		defer runtime.Close()
		runs, err = runtime.ListRuns(ctx, filter)
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "runs list: %v\n", err)
		return 1
	}
	if *output == "json" {
		return a.writeJSON(runs)
	}
	if len(runs) == 0 {
		fmt.Fprintln(a.stdout, "No runs found")
		return 0
	}
	for _, run := range runs {
		fmt.Fprintf(a.stdout, "%s\t%s\t%s\t%s\n", run.ID, run.Status, displayEmpty(string(run.Verdict)), run.CleanupStatus)
	}
	return 0
}

func (a *App) runRunsShow(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("runs show", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	output := flags.String("output", "human", "human or json")
	runID, err := parseSinglePositional(flags, args)
	if err != nil {
		return 2
	}
	if runID == "" || !validOutput(*output) {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest runs show [--output human|json] <run-id>")
		return 2
	}
	runtime, svc, code := a.openOrService(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	var run domain.Run
	if svc != nil {
		err = svc.call(ctx, http.MethodGet, "/api/v1/runs/"+url.PathEscape(runID), nil, &run)
	} else {
		defer runtime.Close()
		run, err = runtime.GetRun(ctx, runID)
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "runs show: %v\n", err)
		return 1
	}
	if *output == "json" {
		return a.writeJSON(run)
	}
	fmt.Fprintf(a.stdout, "Run: %s\nStatus: %s\nVerdict: %s\nCleanup: %s\n", run.ID, run.Status, displayEmpty(string(run.Verdict)), run.CleanupStatus)
	if run.InputPath() == "installed-test-pack" {
		fmt.Fprintln(a.stdout, installedPackCoverage)
	} else if run.InputPath() == "owned-existing-feed" {
		fmt.Fprintln(a.stdout, "Coverage: original Native and public History identity only; correlation/window, delivery receipt and semantic task proof remain unproved. No source clear or retry.")
	} else if run.InputPath() == "ordinary-webhook" {
		fmt.Fprintln(a.stdout, "Coverage: ordinary webhook receiver with pinned profile forwarding; native callback/grouping and selected admission are not independently proved. PASS covers declared downstream assertions; physical clear and notification delivery remain unproved.")
	} else {
		fmt.Fprintln(a.stdout, "Coverage: OSCAR Alert Engine ingress; receiver admission and Native Alertmanager bypassed. PASS covers declared downstream assertions, not reliability E2E acceptance. No-match audits do not prove receiver health, selector revision, selected-row isolation or notification delivery.")
	}
	a.printCheckpoints(run.CanonicalReportJSON)
	return 0
}

func (a *App) runBackup(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("backup", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	output := flags.String("output", "", "backup database path")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 || *output == "" {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest backup --output <path>")
		return 2
	}
	destination, err := filepath.Abs(*output)
	if err != nil {
		fmt.Fprintf(a.stderr, "backup: %v\n", err)
		return 2
	}
	runtime, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer runtime.Close()
	if err := runtime.Backup(ctx, destination); err != nil {
		fmt.Fprintf(a.stderr, "backup: %v\n", err)
		return 1
	}
	fmt.Fprintf(a.stdout, "Backup written: %s\n", destination)
	return 0
}

type evidenceRuntime interface {
	ExportRun(context.Context, string, string) (evidence.Result, error)
	VerifyBundle(context.Context, string) error
}

type cleanupRuntime interface {
	RetryCleanup(context.Context, string) (domain.Run, error)
}

func (a *App) runCleanup(ctx context.Context, args []string) int {
	if len(args) == 0 || args[0] != "retry" {
		message := "missing cleanup action"
		if len(args) > 0 {
			message = fmt.Sprintf("unknown cleanup action %q", args[0])
		}
		return a.commandUsageError("cleanup", message)
	}
	flags := flag.NewFlagSet("cleanup retry", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	runID, err := parseSinglePositional(flags, args[1:])
	if err != nil {
		return 2
	}
	if runID == "" {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest cleanup retry <run-id>")
		return 2
	}
	runtime, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer runtime.Close()
	cleanup, ok := runtime.(cleanupRuntime)
	if !ok {
		fmt.Fprintln(a.stderr, "cleanup retry is unavailable")
		return 1
	}
	run, err := cleanup.RetryCleanup(ctx, runID)
	if err != nil {
		fmt.Fprintf(a.stderr, "cleanup retry: %v\n", err)
		if run.CleanupStatus == domain.CleanupDirty || run.CleanupStatus == domain.CleanupUnknown {
			return 4
		}
		return 1
	}
	fmt.Fprintf(a.stdout, "Run %s cleanup: %s\n", run.ID, run.CleanupStatus)
	return 0
}

func (a *App) runExport(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("export", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	output := flags.String("output", "", "new evidence bundle path")
	format := flags.String("format", "zip", "zip evidence bundle or html report")
	runID, err := parseSinglePositional(flags, args)
	if err != nil {
		return 2
	}
	if runID == "" || *output == "" || (*format != "zip" && *format != "html") {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest export <run-id> --output <new-path> [--format zip|html]")
		return 2
	}
	destination, err := filepath.Abs(*output)
	if err != nil {
		fmt.Fprintf(a.stderr, "export: %v\n", err)
		return 2
	}
	runtime, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer runtime.Close()
	if *format == "html" {
		reporter, ok := runtime.(interface {
			ExportRunHTML(context.Context, string, string) error
		})
		if !ok {
			fmt.Fprintln(a.stderr, "HTML report export is unavailable")
			return 1
		}
		if err := reporter.ExportRunHTML(ctx, runID, destination); err != nil {
			fmt.Fprintf(a.stderr, "export: %v\n", err)
			return 1
		}
		fmt.Fprintf(a.stdout, "HTML report: %s\n", destination)
		return 0
	}
	operations, ok := runtime.(evidenceRuntime)
	if !ok {
		fmt.Fprintln(a.stderr, "evidence export is unavailable")
		return 1
	}
	result, err := operations.ExportRun(ctx, runID, destination)
	if err != nil {
		fmt.Fprintf(a.stderr, "export: %v\n", err)
		return 1
	}
	fmt.Fprintf(a.stdout, "Evidence bundle: %s\nSHA256: %s\n", result.Path, result.SHA256)
	return 0
}

func (a *App) runVerifyBundle(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("verify-bundle", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	bundlePath, err := parseSinglePositional(flags, args)
	if err != nil {
		return 2
	}
	if bundlePath == "" {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest verify-bundle <zip-path>")
		return 2
	}
	runtime, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer runtime.Close()
	operations, ok := runtime.(evidenceRuntime)
	if !ok {
		fmt.Fprintln(a.stderr, "evidence verification is unavailable")
		return 1
	}
	if err := operations.VerifyBundle(ctx, bundlePath); err != nil {
		fmt.Fprintf(a.stderr, "verify-bundle: %v\n", err)
		return 1
	}
	fmt.Fprintln(a.stdout, "Evidence bundle verified")
	return 0
}

func commonConfigFlags(flags *flag.FlagSet) (*string, *string) {
	return flags.String("config", "", "configuration file"), flags.String("data-dir", "", "local state directory")
}

func parseSinglePositional(flags *flag.FlagSet, args []string) (string, error) {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		positional := args[0]
		if err := flags.Parse(args[1:]); err != nil {
			return "", err
		}
		if flags.NArg() != 0 {
			return "", fmt.Errorf("expected exactly one positional argument")
		}
		return positional, nil
	}
	if err := flags.Parse(args); err != nil {
		return "", err
	}
	if flags.NArg() != 1 {
		return "", fmt.Errorf("expected exactly one positional argument")
	}
	return flags.Arg(0), nil
}

func (a *App) openRuntime(ctx context.Context, overrides config.Overrides) (ApplicationRuntime, int) {
	if a.open == nil {
		fmt.Fprintln(a.stderr, "durable runtime is unavailable")
		return nil, 1
	}
	settings, err := config.Load(a.getenv, overrides)
	if err != nil {
		fmt.Fprintf(a.stderr, "configuration: %v\n", err)
		return nil, 2
	}
	runtime, err := a.open(ctx, settings)
	if err != nil {
		fmt.Fprintf(a.stderr, "open runtime: %v\n", err)
		return nil, 1
	}
	return runtime, 0
}

func (a *App) writeJSON(data any) int {
	encoder := json.NewEncoder(a.stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(struct {
		APIVersion string `json:"apiVersion"`
		Data       any    `json:"data"`
	}{APIVersion: outputAPIVersion, Data: data}); err != nil {
		fmt.Fprintf(a.stderr, "encode JSON output: %v\n", err)
		return 1
	}
	return 0
}

func validOutput(output string) bool { return output == "human" || output == "json" }

func displayEmpty(value string) string {
	if value == "" {
		return "-"
	}
	return value
}
