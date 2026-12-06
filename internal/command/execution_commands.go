package command

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"

	campaign "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/compiler"
	"github.com/cmetech/oscar-corrtest/internal/config"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/scenario"
	"gopkg.in/yaml.v3"
)

const pipelineModeValues = "publication_disabled, phase_a_audit_only, phase_b_dispatch, or unknown"

type correlationRuntime interface {
	PreviewBuiltin(context.Context, string, string, string) (compiler.Plan, error)
	ExecuteBuiltin(context.Context, string, string, string) (domain.Run, error)
}

type customCorrelationRuntime interface {
	PreviewScenario(context.Context, string, scenario.Scenario, string) (compiler.Plan, error)
	ExecuteScenario(context.Context, string, scenario.Scenario, string) (domain.Run, error)
}

func (a *App) runScenario(ctx context.Context, args []string) int {
	if len(args) == 0 {
		return a.commandUsageError("scenario", "missing scenario action")
	}
	if args[0] == "validate" {
		return a.runScenarioValidate(args[1:])
	}
	if args[0] == "import" {
		return a.runScenarioImport(ctx, args[1:])
	}
	if args[0] == "export" {
		return a.runScenarioExport(ctx, args[1:])
	}
	if args[0] != "list" {
		return a.commandUsageError("scenario", fmt.Sprintf("unknown scenario action %q", args[0]))
	}
	flags := flag.NewFlagSet("scenario list", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	output := flags.String("output", "human", "human or json")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 || !validOutput(*output) {
		return 2
	}
	type summary struct {
		Name      string `json:"name"`
		Pattern   string `json:"pattern"`
		CaseCount int    `json:"caseCount"`
		ID        string `json:"id,omitempty"`
		Source    string `json:"source"`
	}
	var values []summary
	for _, item := range scenario.AllBuiltins() {
		values = append(values, summary{Name: item.Name, Pattern: item.Pattern, CaseCount: len(item.Cases), Source: "built-in"})
	}
	if a.open != nil {
		application, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
		if code != 0 {
			return code
		}
		defer application.Close()
		if catalog, ok := application.(scenarioCatalogRuntime); ok {
			items, err := catalog.ListScenarios(ctx)
			if err != nil {
				fmt.Fprintf(a.stderr, "scenario list: %v\n", err)
				return 1
			}
			for _, item := range items {
				values = append(values, summary{ID: item.ID, Name: item.Name, Source: "imported"})
			}
		}
	}
	if *output == "json" {
		return a.writeJSON(values)
	}
	for _, item := range values {
		fmt.Fprintf(a.stdout, "%s\t%s\t%d cases\t%s\n", item.Pattern, item.Name, item.CaseCount, item.Source)
	}
	return 0
}

type scenarioCatalogRuntime interface {
	ImportScenario(context.Context, []byte, scenario.Scenario) (domain.ScenarioRecord, error)
	ListScenarios(context.Context) ([]domain.ScenarioRecord, error)
}

func (a *App) runScenarioImport(ctx context.Context, args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest scenario import <file> [--output human|json]")
		return 2
	}
	path := args[0]
	flags := flag.NewFlagSet("scenario import", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	output := flags.String("output", "human", "human or json")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 || !validOutput(*output) {
		return 2
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		fmt.Fprintln(a.stderr, "scenario import: file is unavailable, unsafe, or too large")
		return 3
	}
	// #nosec G304 -- the operator-selected source was lstat-validated and size-bounded.
	source, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(a.stderr, "scenario import: could not read source")
		return 3
	}
	var head struct{ Kind string }
	if yaml.Unmarshal(source, &head) == nil && head.Kind == campaign.FileKind {
		return a.importCampaignScenario(ctx, source, *configPath, *dataDir, *output)
	}
	document, err := scenario.Decode(strings.NewReader(string(source)))
	if err != nil {
		fmt.Fprintf(a.stderr, "scenario import: %v\n", err)
		return 3
	}
	application, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer application.Close()
	catalog, ok := application.(scenarioCatalogRuntime)
	if !ok {
		fmt.Fprintln(a.stderr, "scenario import is unavailable")
		return 1
	}
	record, err := catalog.ImportScenario(ctx, source, document)
	if err != nil {
		fmt.Fprintf(a.stderr, "scenario import: %v\n", err)
		return 1
	}
	if *output == "json" {
		return a.writeJSON(record)
	}
	fmt.Fprintf(a.stdout, "Imported scenario %s (%s)\n", record.Name, record.ID)
	return 0
}

type campaignScenarioRuntime interface {
	SaveCampaignScenario(context.Context, []byte) (domain.CampaignScenarioVersion, bool, error)
	CampaignScenarioVersion(context.Context, string) (domain.CampaignScenarioVersion, error)
}

// importCampaignScenario stores a campaign scenario file as a new immutable
// version under its id; identical content reports the existing version.
func (a *App) importCampaignScenario(ctx context.Context, source []byte, configPath, dataDir, output string) int {
	if _, err := campaign.DecodeFile(bytes.NewReader(source)); err != nil {
		fmt.Fprintf(a.stderr, "scenario import: %v\n", err)
		return 3
	}
	application, code := a.openRuntime(ctx, config.Overrides{ConfigPath: configPath, DataDir: dataDir})
	if code != 0 {
		return code
	}
	defer application.Close()
	store, ok := application.(campaignScenarioRuntime)
	if !ok {
		fmt.Fprintln(a.stderr, "scenario import is unavailable")
		return 1
	}
	v, created, err := store.SaveCampaignScenario(ctx, source)
	if err != nil {
		fmt.Fprintf(a.stderr, "scenario import: %v\n", err)
		return 1
	}
	if output == "json" {
		return a.writeJSON(struct {
			domain.CampaignScenarioVersion
			Created bool `json:"created"`
		}{v, created})
	}
	verb := "Saved"
	if !created {
		verb = "Unchanged, already"
	}
	fmt.Fprintf(a.stdout, "%s campaign scenario %s@%d (sha256 %s)\n", verb, v.Name, v.Version, v.SHA256)
	return 0
}

// runScenarioExport writes a saved campaign scenario version byte for byte.
func (a *App) runScenarioExport(ctx context.Context, args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest scenario export <name>[@version]")
		return 2
	}
	ref := args[0]
	flags := flag.NewFlagSet("scenario export", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return 2
	}
	application, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer application.Close()
	store, ok := application.(campaignScenarioRuntime)
	if !ok {
		fmt.Fprintln(a.stderr, "scenario export is unavailable")
		return 1
	}
	v, err := store.CampaignScenarioVersion(ctx, ref)
	if err != nil {
		fmt.Fprintf(a.stderr, "scenario export: %v\n", err)
		return 3
	}
	if _, err := a.stdout.Write(v.Source); err != nil {
		fmt.Fprintf(a.stderr, "scenario export: %v\n", err)
		return 1
	}
	return 0
}

func (a *App) runScenarioValidate(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest scenario validate <file> [--output human|json]")
		return 2
	}
	path := args[0]
	flags := flag.NewFlagSet("scenario validate", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	output := flags.String("output", "human", "human or json")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 || !validOutput(*output) {
		return 2
	}
	// #nosec G304 -- the command intentionally validates an operator-selected scenario file.
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(a.stderr, "scenario validate: %v\n", err)
		return 3
	}
	var head struct{ Kind string }
	if yaml.Unmarshal(raw, &head) == nil && head.Kind == campaign.FileKind {
		return a.validateCampaignFile(raw, *output)
	}
	document, err := scenario.Decode(bytes.NewReader(raw))
	if err != nil {
		fmt.Fprintf(a.stderr, "scenario validate: %v\n", err)
		return 3
	}
	result := struct {
		Valid   bool   `json:"valid"`
		Name    string `json:"name"`
		Pattern string `json:"pattern"`
	}{true, document.Name, document.Pattern}
	if *output == "json" {
		return a.writeJSON(result)
	}
	fmt.Fprintf(a.stdout, "Valid scenario: %s (%s)\n", document.Name, document.Pattern)
	return 0
}

// validateCampaignFile validates a campaign scenario file (OSC-490).
func (a *App) validateCampaignFile(raw []byte, output string) int {
	f, err := campaign.DecodeFile(bytes.NewReader(raw))
	if err != nil {
		fmt.Fprintf(a.stderr, "scenario validate: %v\n", err)
		return 3
	}
	if output == "json" {
		return a.writeJSON(struct {
			Valid   bool   `json:"valid"`
			Kind    string `json:"kind"`
			ID      string `json:"id"`
			Version string `json:"version"`
		}{true, f.Kind, f.ID, f.Version})
	}
	fmt.Fprintf(a.stdout, "Valid campaign scenario: %s@%s\n", f.ID, f.Version)
	return 0
}

func (a *App) runPlan(ctx context.Context, args []string) int {
	return a.runPlanOrExecute(ctx, args, false)
}

func (a *App) runCorrelation(ctx context.Context, args []string) int {
	return a.runPlanOrExecute(ctx, args, true)
}

func (a *App) runPlanOrExecute(ctx context.Context, args []string, execute bool) int {
	name := "plan"
	if execute {
		name = "run"
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	target := flags.String("target", "", "target ID")
	mode := flags.String("pipeline-mode", "", "publication_disabled, phase_a_audit_only, phase_b_dispatch, or unknown")
	output := flags.String("output", "human", "human or json")
	var detach *bool
	var requestID *string
	if execute {
		detach = flags.Bool("detach", false, "start the run in the service, print its ID and exit")
		requestID = flags.String("client-request-id", "", "with --detach: retrying with the same ID returns the existing run")
	}
	source := ""
	parseArgs := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		source, parseArgs = args[0], args[1:]
	}
	if err := flags.Parse(parseArgs); err != nil {
		return 2
	}
	if source == "" && flags.NArg() == 1 {
		source = flags.Arg(0)
	}
	if flags.NArg() > 1 || source == "" || *target == "" || !validOutput(*output) {
		fmt.Fprintf(a.stderr, "usage: oscar-corrtest %s <builtin:pattern|scenario-file> --target <id> --pipeline-mode <mode>\n", name)
		return 2
	}
	builtin := strings.HasPrefix(source, "builtin:")
	pattern := strings.TrimPrefix(source, "builtin:")
	var custom scenario.Scenario
	var document []byte
	if !builtin {
		// #nosec G304 -- plan/run intentionally consumes an operator-selected scenario file.
		raw, err := os.ReadFile(source)
		if err != nil {
			fmt.Fprintf(a.stderr, "%s: %v\n", name, err)
			return 3
		}
		document = raw
		custom, err = scenario.Decode(bytes.NewReader(raw))
		if err != nil {
			fmt.Fprintf(a.stderr, "%s: %v\n", name, err)
			return 3
		}
		pattern = custom.Pattern
	}
	if !validPipelineMode(*mode) {
		fmt.Fprintln(a.stderr, "pipeline mode must be publication_disabled, phase_a_audit_only, phase_b_dispatch, or unknown")
		return 2
	}
	overrides := config.Overrides{ConfigPath: *configPath, DataDir: *dataDir}
	var application ApplicationRuntime
	code := 0
	if execute && *detach {
		svc, code := a.serviceOnly(ctx, overrides)
		if code != 0 {
			return code
		}
		return a.startDetached(ctx, svc, *target, *mode, pattern, builtin, document, *requestID, *output)
	}
	if execute {
		var svc *serviceClient
		if application, svc, code = a.openOrService(ctx, overrides); svc != nil {
			return a.runViaService(ctx, svc, *target, *mode, pattern, builtin, document, *output)
		}
	} else {
		application, code = a.openRuntime(ctx, overrides)
	}
	if code != 0 {
		return code
	}
	defer application.Close()
	if p, ok := application.(interface {
		PendingRecovery(context.Context, string) (string, error)
	}); ok && execute {
		// No service runs: a standalone run must not race recovery (AC-6).
		why, err := p.PendingRecovery(ctx, *target)
		if err != nil {
			fmt.Fprintf(a.stderr, "run: %v\n", err)
			return 3
		}
		if why != "" {
			fmt.Fprintf(a.stderr, "run: refusing a standalone run: %s; start the CorrTest service to recover it\n", why)
			return 3
		}
	}
	execution, ok := application.(correlationRuntime)
	if !ok {
		fmt.Fprintln(a.stderr, "correlation execution is unavailable")
		return 3
	}
	if !execute {
		var plan compiler.Plan
		var err error
		if builtin {
			plan, err = execution.PreviewBuiltin(ctx, *target, pattern, *mode)
		} else if customExecution, ok := application.(customCorrelationRuntime); ok {
			plan, err = customExecution.PreviewScenario(ctx, *target, custom, *mode)
		} else {
			err = fmt.Errorf("custom scenario execution is unavailable")
		}
		if err != nil {
			fmt.Fprintf(a.stderr, "plan: %v\n", err)
			return 3
		}
		if *output == "json" {
			return a.writeJSON(plan)
		}
		fmt.Fprintf(a.stdout, "Pattern: %s\nRules: %d\nAlerts: %d\nMaximum duration: %s\n", plan.Pattern, plan.MutationBudget.Rules, plan.MutationBudget.Alerts, plan.MaxDuration)
		return 0
	}
	var run domain.Run
	var err error
	if builtin {
		run, err = execution.ExecuteBuiltin(ctx, *target, pattern, *mode)
	} else if customExecution, ok := application.(customCorrelationRuntime); ok {
		run, err = customExecution.ExecuteScenario(ctx, *target, custom, *mode)
	} else {
		err = fmt.Errorf("custom scenario execution is unavailable")
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "run: %v\n", err)
		return 3
	}
	return a.printRun(run, *output)
}

func runStartBody(target, mode, pattern string, builtin bool, document []byte) map[string]string {
	body := map[string]string{"target": target, "pipelineMode": mode}
	if builtin {
		body["builtin"] = pattern
	} else {
		body["scenario"] = string(document)
	}
	return body
}

// startDetached starts the run in the service and prints its ID (OSC-495 AC-1).
// A start without --client-request-id gets a random one, so a retry needs the flag.
func (a *App) startDetached(ctx context.Context, svc *serviceClient, target, mode, pattern string, builtin bool, document []byte, requestID, output string) int {
	body := runStartBody(target, mode, pattern, builtin, document)
	if requestID != "" {
		body["clientRequestId"] = requestID
	}
	var run domain.Run
	if err := svc.call(ctx, http.MethodPost, "/api/v1/runs", body, &run); err != nil {
		fmt.Fprintf(a.stderr, "run: %v\n", err)
		return 3
	}
	if output == "json" {
		return a.writeJSON(map[string]string{"id": run.ID, "status": string(run.Status)})
	}
	fmt.Fprintf(a.stdout, "%s\n", run.ID)
	return 0
}

// runViaService starts the run in the service and follows it to the end.
func (a *App) runViaService(ctx context.Context, svc *serviceClient, target, mode, pattern string, builtin bool, document []byte, output string) int {
	var run domain.Run
	if err := svc.call(ctx, http.MethodPost, "/api/v1/runs", runStartBody(target, mode, pattern, builtin, document), &run); err != nil {
		fmt.Fprintf(a.stderr, "run: %v\n", err)
		return 3
	}
	id := run.ID
	run, err := svc.waitRun(ctx, id)
	if err != nil {
		fmt.Fprintf(a.stderr, "run %s: %v; the run continues in the service: 'runs stop %s' stops it\n", id, err, id)
		return 3
	}
	return a.printRun(run, output)
}

func (a *App) printRun(run domain.Run, output string) int {
	if output == "json" {
		if code := a.writeJSON(run); code != 0 {
			return code
		}
	} else {
		fmt.Fprintf(a.stdout, "Run: %s\nVerdict: %s\nCleanup: %s\n", run.ID, run.Verdict, run.CleanupStatus)
		if run.InputPath() == "ordinary-webhook" {
			fmt.Fprintln(a.stdout, "Coverage: ordinary webhook receiver with pinned profile forwarding; native callback/grouping and selected admission are not independently proved. PASS covers declared downstream assertions; physical clear and notification delivery remain unproved.")
		} else {
			fmt.Fprintln(a.stdout, "Coverage: OSCAR Alert Engine ingress; receiver admission and Native Alertmanager bypassed. PASS covers declared downstream assertions, not reliability E2E acceptance. No-match audits do not prove receiver health, selector revision, selected-row isolation or notification delivery.")
		}
		a.printCheckpoints(run.CanonicalReportJSON)
	}
	return runExitCode(run)
}

func validPipelineMode(mode string) bool {
	switch mode {
	case "publication_disabled", "phase_a_audit_only", "phase_b_dispatch", "unknown":
		return true
	default:
		return false
	}
}

func runExitCode(run domain.Run) int {
	if run.CleanupStatus == domain.CleanupDirty || run.CleanupStatus == domain.CleanupUnknown {
		return 4
	}
	switch run.Verdict {
	case domain.VerdictPass, domain.VerdictSkipped:
		return 0
	case domain.VerdictFail:
		return 1
	case domain.VerdictInconclusive:
		return 2
	default:
		return 3
	}
}

func (a *App) printCheckpoints(raw json.RawMessage) {
	var report struct {
		Checkpoints []struct {
			Code, Name, Verdict string
			AfterEvent          int
		}
	}
	if json.Unmarshal(raw, &report) != nil {
		return
	}
	for _, point := range report.Checkpoints {
		fmt.Fprintf(a.stdout, "Checkpoint %s/%s after input %d: %s\n", point.Code, point.Name, point.AfterEvent, point.Verdict)
	}
}
