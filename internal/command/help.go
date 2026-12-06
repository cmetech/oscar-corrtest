package command

import (
	"fmt"
	"io"
	"strings"
)

type helpItem struct {
	name        string
	description string
}

type helpTopic struct {
	usage       string
	description string
	commands    []helpItem
	options     []helpItem
	examples    []string
	notes       []string
}

var helpTopics = map[string]helpTopic{
	"history-qualify": {
		usage:       "oscar-corrtest history-qualify <plan|fanin-plan|run|observe|report> [options]",
		description: "Qualify ordinary History lifecycles with operator-owned read-only SQL evidence.",
		commands:    []helpItem{{"plan", "Generate a private finite synthetic schedule offline."}, {"fanin-plan", "Generate bounded native variants targeting shared History rows."}, {"run", "Offer once through the pinned ordinary webhook and record evidence."}, {"observe", "Recollect after external cleanup without sending alerts."}, {"report", "Export a verified CorrTest evidence ZIP from the retained ledger."}},
		notes:       []string{"Isolated targets only. Operator cleanup acknowledgement is mandatory before offers. No resume, retry or automatic clear.", "Exit 1: behavior failure; 2: invalid invocation; 3: inconclusive evidence; 4: case PASS with cleanup outstanding. Capacity is independently unqualified."},
	},
	"history-qualify plan":       {usage: "oscar-corrtest history-qualify plan --run-id <unique-id> --target <isolated-id> --output <new-plan.json> [--start <RFC3339>] [--repeats 3] [--spacing-seconds 90] [--validity-seconds 60]", description: "Generate the fixed lifecycle schedule without network access."},
	"history-qualify fanin-plan": {usage: "oscar-corrtest history-qualify fanin-plan --run-id <unique-id> --target <isolated-id> --output <new-plan.json> [--start <RFC3339>] [--hot-keys 1] [--repeats 3] [--age-hot-receipts]", description: "Generate four native severity variants per shared History key; 1–16 keys and 1–32 measured rounds, fixed 15-second cadence."},
	"history-qualify run":        {usage: "oscar-corrtest history-qualify run --plan <plan.json> --directory <new-directory> --webhook-url <ordinary-url> --api-key-env <variable> --mysql-defaults-file <private-file> --expected-db-host <hostname> --confirm-isolated-target <id> --external-cleanup [--ca-file <pem>] [--settle-seconds 30]", description: "Record finite real ingress offers and bounded read-only database observations.", notes: []string{"Use a MySQL account restricted to required SELECT access. Never pass literal credentials on the command line.", "Retain the directory even after interruption; source expiry does not clear guarded History alarms."}},
	"history-qualify observe":    {usage: "oscar-corrtest history-qualify observe --directory <directory> --mysql-defaults-file <private-file> --expected-db-host <hostname> --confirm-isolated-target <id>", description: "Recollect terminal responsibility after normal operator cleanup; never resend."},
	"history-qualify report":     {usage: "oscar-corrtest history-qualify report --directory <directory> --output <new-evidence.zip>", description: "Export ledger, plan and semantic results using CorrTest hash-verified evidence packaging."},
	"test-pack": {
		usage:       "oscar-corrtest test-pack <plan|run|observe-compact> [options]",
		description: "Validate an original installed kit or run its fixed fifteen-input initial Flood audit scope.",
		commands:    []helpItem{{"plan", "Validate copied kit/installation offline without runtime, credentials or network."}, {"run", "Use original validated artifacts and stored API/receiver targets."}, {"observe-compact", "Collect a read-only compact scope observation with original installation bindings."}},
		notes:       []string{"Ownership is operator-declared. No installation mutation, generic scenario, resume, retry or source clear. Exit4 retains DIRTY/UNKNOWN responsibility."},
	},
	"test-pack plan": installedPackHelp("plan"),
	"test-pack run":  installedPackHelp("run"),
	"test-pack observe-compact": {
		usage:       "oscar-corrtest test-pack observe-compact [options]",
		description: "Collect authenticated compact evidence between original installed configuration checks.",
		options: []helpItem{
			{"--manifest <file>", "Original kit manifest.json."},
			{"--manifest-sha256 <hash>", "Separately trusted release pin."},
			{"--installation <directory>", "Original completed installation evidence."},
			{"--ownership <file>", "Original exclusive lab ownership declaration."},
			{"--api-base <url>", "Exact original API base."},
			{"--target <id>", "Stored API target with verified TLS and unrestricted read authority."},
			{"--evidence <file>", "New exclusive private observation artifact; parent directory must exist."},
			{"--output <format>", "human or json summary, without raw response bodies."},
			{"--config <path>", "Configuration file path."},
			{"--data-dir <path>", "Existing OSCAR Test Console state directory."},
		},
		notes: []string{"Read-only observation; not scenario PASS. No alerts, rule updates, source clears or retries.",
			"Scope comes from verified runtime readback; zero roots does not prove source-processing completeness.",
			"Retain original kit/installation and ownership files for independent replay. Unavailable evidence exits 3."},
	},
	"owned-existing-feed": {
		usage:       "oscar-corrtest owned-existing-feed <plan|run> --manifest <file> [options]",
		description: "Use six fixed firing fixtures in an externally owned immutable lab.",
		commands:    []helpItem{{"plan", "Validate and display the finite plan without network I/O."}, {"run", "Record, send once and verify Native/History identity."}},
		notes:       []string{"PASS covers identity only, not correlation/window, delivery receipt or task completion. No physical clear or replay is provided. Exit 4 retains DIRTY/UNKNOWN responsibility."},
	},
	"owned-existing-feed plan": {
		usage:       "oscar-corrtest owned-existing-feed plan --manifest <file> [options]",
		description: "Validate the pinned profile/Mapping, external ownership reference and observer origins without opening runtime or contacting targets.",
		options:     []helpItem{{"--manifest <file>", "Strict finite owned-lab plan JSON (at most 2 MiB)."}, {"--output <format>", "human or json."}},
		examples:    []string{"oscar-corrtest owned-existing-feed plan --manifest owned-lab.json"},
	},
	"owned-existing-feed run": {
		usage:       "oscar-corrtest owned-existing-feed run --manifest <file> [options]",
		description: "Send six recorded firing fixtures through real adapters in an externally owned immutable lab; verify original Native and public History identity.",
		options:     []helpItem{{"--manifest <file>", "Strict finite owned-lab plan JSON (at most 2 MiB)."}, {"--output <format>", "human or json."}, {"--config <path>", "Configuration file path."}, {"--data-dir <path>", "Retained private state directory; never reset it to retry a cohort."}},
		examples:    []string{"oscar-corrtest owned-existing-feed run --manifest owned-lab.json --output json"},
		notes:       []string{"External ownership and immutable receiver registry/Mapping installation are trusted preconditions, not proved by caller hashes. No input retries or source clear. Exit 4 retains DIRTY/UNKNOWN responsibility even after identity PASS."},
	},
	"": {
		usage:       "oscar-corrtest <command> [options]",
		description: "Build, run, and preserve evidence for OSCAR alarm-correlation tests.",
		commands: []helpItem{
			{"serve", "Start the web UI and API."},
			{"service", "Install and control the user background service."},
			{"target", "Configure OSCAR API targets."},
			{"doctor", "Check whether a target can run trustworthy tests."},
			{"ticket", "Read the ticket OSCAR created in the target's ticket backend."},
			{"scenario", "List, validate, and import test scenarios."},
			{"plan", "Preview rules, alerts, timing, and mutation budget."},
			{"run", "Execute a correlation scenario against OSCAR."},
			{"owned-existing-feed", "Plan or run a finite owned-lab Native/History identity check."},
			{"test-pack", "Validate or run a verified installed initial Flood audit kit."},
			{"history-qualify", "Qualify repeated clears and guarded History outcomes in an isolated lab."},
			{"runs", "List, inspect, and delete preserved runs."},
			{"cleanup", "Retry cleanup for a run."},
			{"retention", "Preview or apply local run retention."},
			{"campaign", "Drive the alerting campaign on a running CorrTest service."},
			{"export", "Export a run as an evidence bundle."},
			{"verify-bundle", "Verify an exported evidence bundle."},
			{"backup", "Back up the local SQLite database."},
			{"version", "Print build version information."},
		},
		examples: []string{
			"oscar-corrtest serve",
			"oscar-corrtest service install",
			"oscar-corrtest service start",
			"oscar-corrtest scenario list",
			"oscar-corrtest help <command>",
		},
		notes: []string{"Run 'oscar-corrtest help <command>' or 'oscar-corrtest <command> --help' for command details."},
	},
	"version": {
		usage:       "oscar-corrtest version",
		description: "Print the release version, source commit, and build timestamp.",
		examples:    []string{"oscar-corrtest version"},
	},
	"serve": {
		usage:       "oscar-corrtest serve [options]",
		description: "Start the embedded web UI and API in the foreground. Stop it with Ctrl-C.",
		options: []helpItem{
			{"--listen <address>", "HTTP listen address (configuration default: 0.0.0.0:8787)."},
			{"--config <path>", "Configuration file path."},
			{"--data-dir <path>", "Local state directory containing the SQLite database and artifacts."},
			{"--allowed-host <name>", "DNS name accepted in the Host header when serving without auth on a non-loopback address; repeatable. IP addresses are always accepted."},
			{"--remote-mode <mode>", "Optional authentication: bearer (Authorization header only, no browser login; for campaign workers) or trusted-proxy."},
			{"--auth-token-env <name>", "Environment variable containing the bearer token."},
			{"--auth-token-file <path>", "Absolute file containing the bearer token."},
			{"--auth-token-systemd <name>", "systemd credential containing the bearer token."},
			{"--proxy-header <name>", "Canonical identity header used in trusted-proxy mode."},
			{"--proxy-value <value>", "Required identity value used in trusted-proxy mode."},
			{"--trusted-proxy <CIDRs>", "Comma-separated trusted proxy CIDRs."},
			{"--tls-cert <path>", "TLS certificate file; requires --tls-key."},
			{"--tls-key <path>", "TLS private key file; requires --tls-cert."},
		},
		examples: []string{
			"oscar-corrtest serve",
			"oscar-corrtest serve --listen 127.0.0.1:8787",
			"oscar-corrtest serve --data-dir /var/tmp/corrtest",
		},
		notes: []string{"The OSCAR API key can be saved from the Operations page after the UI starts."},
	},
	"service": {
		usage:       "oscar-corrtest service <action>",
		description: "Install and control oscar-corrtest as a user-scoped background service.",
		commands: []helpItem{
			{"install", "Create the user service definition without starting it."},
			{"start", "Start the installed user service."},
			{"stop", "Stop the user service."},
			{"restart", "Restart the user service."},
			{"status", "Show installation and running state."},
			{"logs", "Stream or print service logs."},
			{"uninstall", "Remove the user service definition."},
		},
		examples: []string{
			"oscar-corrtest service install",
			"oscar-corrtest service start",
			"oscar-corrtest service status",
		},
		notes: []string{"Install and start are separate, explicit operations."},
	},
	"service install": {
		usage:       "oscar-corrtest service install",
		description: "Create a launchd, systemd, or Windows user-service definition. This does not start the service.",
		examples:    []string{"oscar-corrtest service install", "oscar-corrtest service start"},
	},
	"service start": {
		usage:       "oscar-corrtest service start",
		description: "Start the previously installed user background service.",
		examples:    []string{"oscar-corrtest service install", "oscar-corrtest service start", "oscar-corrtest service status"},
		notes:       []string{"Run 'oscar-corrtest service install' once before starting the service."},
	},
	"service stop": {
		usage:       "oscar-corrtest service stop",
		description: "Stop the installed user background service without removing its definition or data.",
		examples:    []string{"oscar-corrtest service stop", "oscar-corrtest service status"},
	},
	"service restart": {
		usage:       "oscar-corrtest service restart",
		description: "Restart the installed user background service after configuration or binary changes.",
		examples:    []string{"oscar-corrtest service restart", "oscar-corrtest service status"},
	},
	"service status": {
		usage:       "oscar-corrtest service status",
		description: "Report whether the user background service is running, stopped, or not installed.",
		examples:    []string{"oscar-corrtest service status"},
		notes:       []string{"Exit status 0 means running; 3 means stopped or not installed."},
	},
	"service logs": {
		usage:       "oscar-corrtest service logs [options]",
		description: "Show recent background-service logs and follow new records by default.",
		options: []helpItem{
			{"--lines <number>", "Number of recent records to show (default 200)."},
			{"--no-follow", "Print recent records and exit instead of following."},
		},
		examples: []string{"oscar-corrtest service logs", "oscar-corrtest service logs --lines 100 --no-follow"},
	},
	"service uninstall": {
		usage:       "oscar-corrtest service uninstall",
		description: "Remove the user background-service definition without deleting corrtest data.",
		examples:    []string{"oscar-corrtest service stop", "oscar-corrtest service uninstall"},
	},
	"target": {
		usage:       "oscar-corrtest target <action>",
		description: "Create and inspect OSCAR API target definitions.",
		commands: []helpItem{
			{"add", "Add an OSCAR target and credential reference."},
			{"list", "List configured targets."},
		},
		examples: []string{"oscar-corrtest target add --name lab --url https://oscar.example --credential-env OSCAR_API_KEY", "oscar-corrtest target list"},
	},
	"target add": {
		usage:       "oscar-corrtest target add [options]",
		description: "Store an OSCAR target. Supply at most one credential reference; external OSCAR APIs use X-API-Key.",
		options: append(commonHelpOptions(),
			helpItem{"--name <name>", "Target display name (required)."},
			helpItem{"--url <URL>", "OSCAR base URL (required)."},
			helpItem{"--api-profile <name>", "OSCAR API contract profile (default public-v1)."},
			helpItem{"--credential-env <name>", "Environment variable containing the API key."},
			helpItem{"--credential-file <path>", "Mounted file containing the API key."},
			helpItem{"--credential-systemd <name>", "systemd credential containing the API key."},
			helpItem{"--ca-file <path>", "Custom CA certificate file."},
			helpItem{"--insecure", "Disable TLS certificate verification for this target."},
			helpItem{"--disposable", "Mark the OSCAR disposable: runs may change its global settings (they restore them). Default: not disposable, global effects refused."},
			helpItem{"--receiver-url <URL>", "Optional full corrtest_ordinary_v1 webhook profile endpoint."},
			helpItem{"--receiver-validity-seconds <seconds>", "Explicit native firing horizon (60–3600); must cover scenario plus 90s."},
			helpItem{"--receiver-credential-env <name>", "Separate receiver API-key environment reference."},
			helpItem{"--receiver-credential-file <path>", "Separate receiver mounted credential reference."},
			helpItem{"--receiver-credential-systemd <name>", "Separate receiver systemd credential reference."},
			helpItem{"--receiver-ca-file <path>", "Separate receiver custom CA."},
			helpItem{"--receiver-insecure", "Disable receiver TLS verification."},
			helpItem{"--ticket-backend <kind>", "Optional read-only ticket backend: elastic (Kibana Cases)."},
			helpItem{"--ticket-url <URL>", "Ticket backend base URL, for example https://kibana.example:5601."},
			helpItem{"--ticket-credential-env <name>", "Ticket backend API-key environment reference."},
			helpItem{"--ticket-credential-file <path>", "Ticket backend mounted credential reference."},
			helpItem{"--ticket-credential-systemd <name>", "Ticket backend systemd credential reference."},
			helpItem{"--ticket-ca-file <path>", "Ticket backend custom CA."},
			helpItem{"--ticket-insecure", "Disable ticket backend TLS verification."},
			helpItem{"--output <format>", "Output format: human or json (default human)."},
		),
		examples: []string{"export OSCAR_API_KEY='your-key'", "oscar-corrtest target add --name lab --url https://oscar.example --credential-env OSCAR_API_KEY"},
	},
	"target list": {
		usage:       "oscar-corrtest target list [options]",
		description: "List configured OSCAR targets without exposing credential values.",
		options:     append(commonHelpOptions(), helpItem{"--output <format>", "Output format: human or json (default human)."}),
		examples:    []string{"oscar-corrtest target list", "oscar-corrtest target list --output json"},
	},
	"doctor": {
		usage:       "oscar-corrtest doctor --target <id> --pipeline-mode <mode> [options]",
		description: "Verify direct Alert Engine API access, rule validation, reserved-label survival, and requested pipeline compatibility; ordinary receiver readiness is not tested.",
		options: append(commonHelpOptions(),
			helpItem{"--target <id>", "Configured target ID (required)."},
			helpItem{"--pipeline-mode <mode>", pipelineModeValues + " (required)."},
			helpItem{"--output <format>", "Output format: human or json (default human)."},
		),
		examples: []string{"oscar-corrtest target list", "oscar-corrtest doctor --target tgt_lab --pipeline-mode phase_b_dispatch"},
		notes: []string{
			"Exit status 0 means compatible; 2 means incompatible or invalid usage.",
			"Exit status 3 means diagnostic or OSCAR failure; 1 means a local runtime or output failure.",
		},
	},
	"ticket": {
		usage:       "oscar-corrtest ticket <action>",
		description: "Verify tickets OSCAR created, read-only.",
		commands:    []helpItem{{"case", "Find and show the case for an OSCAR ticket ID or alert fingerprint."}},
		examples:    []string{"oscar-corrtest ticket case --target tgt_lab --ticket-id <case-id>"},
	},
	"ticket case": {
		usage:       "oscar-corrtest ticket case --target <id> (--ticket-id <id> | --fingerprint <fp>) [options]",
		description: "Poll the target's ticket backend (Kibana Cases, GET only) and show title, status, severity, comments and timestamps.",
		options: append(commonHelpOptions(),
			helpItem{"--target <id>", "Configured target ID with a ticket backend (required)."},
			helpItem{"--ticket-id <id>", "OSCAR ticket ID, which is the Kibana case ID."},
			helpItem{"--fingerprint <fp>", "Alert fingerprint searched in case title and description."},
			helpItem{"--wait <duration>", "How long to poll for the case (default 30s)."},
			helpItem{"--output <format>", "Output format: human or json (default human)."},
		),
		examples: []string{"oscar-corrtest ticket case --target tgt_lab --fingerprint 3f2a9c --wait 2m --output json"},
		notes:    []string{"Exit status 4 means no case matched within --wait; the last query is printed.", "Exit status 3 means a ticket backend failure; 2 means invalid usage."},
	},
	"scenario": {
		usage:       "oscar-corrtest scenario <action>",
		description: "Discover built-in scenarios and validate or import custom scenario YAML.",
		commands: []helpItem{
			{"list", "List built-in and imported scenarios."},
			{"validate", "Validate a scenario file without saving it."},
			{"import", "Validate and save a scenario file; a campaign scenario is saved as a new immutable version."},
			{"export", "Write a saved campaign scenario version (name or name@N) byte for byte."},
		},
		examples: []string{"oscar-corrtest scenario list", "oscar-corrtest scenario validate scenario.yaml", "oscar-corrtest scenario import scenario.yaml", "oscar-corrtest scenario export my-soak@2 > my-soak.yaml"},
	},
	"scenario list": {
		usage:       "oscar-corrtest scenario list [options]",
		description: "List built-in patterns and any scenarios imported into the local catalog.",
		options:     append(commonHelpOptions(), helpItem{"--output <format>", "Output format: human or json (default human)."}),
		examples:    []string{"oscar-corrtest scenario list", "oscar-corrtest scenario list --output json"},
	},
	"scenario validate": {
		usage:       "oscar-corrtest scenario validate <file> [options]",
		description: "Parse and validate a custom scenario YAML file without changing local state.",
		options:     []helpItem{{"--output <format>", "Output format: human or json (default human)."}},
		examples:    []string{"oscar-corrtest scenario validate scenario.yaml", "oscar-corrtest scenario validate scenario.yaml --output json"},
		notes:       []string{"Exit status 3 means the source file is unavailable, unsafe, or invalid; 1 means an output failure."},
	},
	"scenario import": {
		usage:       "oscar-corrtest scenario import <file> [options]",
		description: "Validate and save a custom scenario YAML file in the local catalog.",
		options:     append(commonHelpOptions(), helpItem{"--output <format>", "Output format: human or json (default human)."}),
		examples:    []string{"oscar-corrtest scenario import scenario.yaml", "oscar-corrtest scenario list"},
		notes:       []string{"Exit status 3 means the source file is unavailable, unsafe, or invalid; 1 means a runtime or persistence failure."},
	},
	"scenario export": {
		usage:       "oscar-corrtest scenario export <name>[@version] [options]",
		description: "Write a saved campaign scenario version to standard output exactly as it was imported; without @version, the latest.",
		options:     commonHelpOptions(),
		examples:    []string{"oscar-corrtest scenario export my-soak", "oscar-corrtest scenario export my-soak@2 > my-soak.yaml"},
		notes:       []string{"Exit status 3 means no such saved version; 1 means a runtime or persistence failure."},
	},
	"plan": planOrRunHelp("plan", "Compile and preview a scenario without creating OSCAR rules or injecting alerts."),
	"run":  planOrRunHelp("run", "Execute a scenario, evaluate its assertions, preserve evidence, and clean up owned OSCAR resources."),
	"runs": {
		usage:       "oscar-corrtest runs <action>",
		description: "Query and manage test runs preserved in local storage.",
		commands: []helpItem{
			{"list", "Filter and list saved runs."},
			{"show", "Show one run's status and verdict."},
			{"delete", "Delete one cleanup-safe run and its local evidence."},
			{"stop", "Ask the running CorrTest service to stop one run and clean up."},
			{"watch", "Follow a service run to its end and exit with its verdict code."},
		},
		examples: []string{"oscar-corrtest runs list", "oscar-corrtest runs show <run-id>", "oscar-corrtest runs delete <run-id> --yes"},
	},
	"runs list": {
		usage:       "oscar-corrtest runs list [options]",
		description: "List saved runs, optionally filtering by target, lifecycle, verdict, cleanup state, or pattern.",
		options: append(commonHelpOptions(),
			helpItem{"--target <id>", "Filter by target ID."},
			helpItem{"--status <status>", "Filter by QUEUED, PREFLIGHT, SETTING_UP, INJECTING, OBSERVING, ASSERTING, CANCELLING, CLEANING_UP, INTERRUPTED, RECOVERING, or COMPLETED."},
			helpItem{"--verdict <verdict>", "Filter by PASS, FAIL, INCONCLUSIVE, ERROR, or SKIPPED."},
			helpItem{"--cleanup <status>", "Filter by CLEAN, DIRTY, NOT_REQUIRED, or UNKNOWN."},
			helpItem{"--pattern <pattern>", "Filter by correlation pattern."},
			helpItem{"--output <format>", "Output format: human or json (default human)."},
		),
		examples: []string{"oscar-corrtest runs list", "oscar-corrtest runs list --pattern flood --verdict PASS", "oscar-corrtest runs list --output json"},
	},
	"runs show": {
		usage:       "oscar-corrtest runs show <run-id> [options]",
		description: "Show the stored lifecycle, verdict, and cleanup state for one exact run ID.",
		options:     append(commonHelpOptions(), helpItem{"--output <format>", "Output format: human or json (default human)."}),
		examples:    []string{"oscar-corrtest runs show crt_0123456789", "oscar-corrtest runs show crt_0123456789 --output json"},
	},
	"runs stop": {
		usage:       "oscar-corrtest runs stop <run-id> [options]",
		description: "Ask the CorrTest service, which owns every active run, to stop one run. Cleanup starts at once; 'runs show' reports when it completes.",
		options:     append(commonHelpOptions(), helpItem{"--output <format>", "Output format: human or json (default human)."}),
		examples:    []string{"oscar-corrtest runs stop crt_0123456789"},
		notes:       []string{"Needs the running service; without it the command changes nothing and exits 1."},
	},
	"runs watch": {
		usage:       "oscar-corrtest runs watch <run-id> [options]",
		description: "Follow a run owned by the CorrTest service, for example one started with 'run --detach'. Prints one line per status change and reconnects after a dropped connection.",
		options:     append(commonHelpOptions(), helpItem{"--output <format>", "Output format: human or json lines (default human)."}),
		examples:    []string{"oscar-corrtest runs watch crt_0123456789 --output json"},
		notes: []string{
			"Exit status: 0 PASS, 1 FAIL, 2 INCONCLUSIVE or SKIPPED, 3 ERROR, INTERRUPTED, unknown run or service lost for 10 minutes, 4 cleanup DIRTY or UNKNOWN (takes precedence).",
			"Needs the running service; 'runs show <run-id> --output json' reads the full result.",
		},
	},
	"runs delete": {
		usage:       "oscar-corrtest runs delete <exact-run-id> --yes [options]",
		description: "Delete one exact cleanup-safe terminal run and its verified local evidence.",
		options:     append(commonHelpOptions(), helpItem{"--yes", "Confirm deletion of the exact run ID."}),
		examples:    []string{"oscar-corrtest runs delete crt_0123456789 --yes"},
		notes:       []string{"This never performs prefix deletion and does not delete OSCAR operator resources."},
	},
	"cleanup": {
		usage:       "oscar-corrtest cleanup <action>",
		description: "Reconcile OSCAR resources owned by a saved test run.",
		commands:    []helpItem{{"retry", "Retry cleanup for one exact run ID."}},
		examples:    []string{"oscar-corrtest cleanup retry <run-id>"},
	},
	"cleanup retry": {
		usage:       "oscar-corrtest cleanup retry <run-id> [options]",
		description: "Retry cleanup of OSCAR resources recorded as owned by one run.",
		options:     commonHelpOptions(),
		examples:    []string{"oscar-corrtest cleanup retry crt_0123456789"},
		notes:       []string{"Exit status 4 means cleanup remains dirty or ownership is unknown."},
	},
	"retention": {
		usage:       "oscar-corrtest retention <action>",
		description: "Preview or delete old cleanup-safe terminal runs from local storage.",
		commands: []helpItem{
			{"preview", "Show runs eligible before a cutoff."},
			{"apply", "Delete eligible runs after explicit confirmation."},
		},
		examples: []string{"oscar-corrtest retention preview --before 2026-08-01T00:00:00Z", "oscar-corrtest retention apply --before 2026-08-01T00:00:00Z --yes"},
	},
	"retention preview": retentionHelp("preview"),
	"retention apply":   retentionHelp("apply"),
	"campaign": {
		usage:       "oscar-corrtest campaign <action>",
		description: "Drive the alerting campaign through the running CorrTest service API.",
		examples:    []string{"oscar-corrtest campaign status --server https://mini:8443 --token-file ./token"},
		commands:    []helpItem{{"precheck", "Run the pre-check suite only."}, {"run", "Start a campaign."}, {"status", "Show one campaign or list recent ones."}, {"stop", "Stop an active campaign."}, {"compare", "Compare campaigns."}, {"export", "Download a completed campaign bundle."}, {"cleanup", "Re-run restore for a completed campaign's open mutations."}},
	},
	"campaign precheck": {
		usage:       "oscar-corrtest campaign precheck --server <url> [--token-file <file>] [options]",
		description: "Run the campaign pre-checks without starting load.",
		options:     append([]helpItem{{"--server <url>", "CorrTest base URL (required)."}, {"--token-file <file>", "Bearer token file, re-read per request; only for a server in --remote-mode bearer."}, {"--ca-file <file>", "CA bundle for the server certificate."}, {"--output <format>", "human or json."}}, []helpItem{{"--scenario <id@version>", "Built-in id@version (default alerting-day@v1). See campaign run help for qualification selectors."}, {"--ack <ids>", "Comma-separated acknowledged warnings."}, {"--skip-lane <lane>", "Switch a lane off for this run (alerting-day@v4: report). B13 then reads skipped; repeatable."}}...),
		examples:    []string{"oscar-corrtest campaign precheck --server https://mini:8443 --token-file ./token"},
		notes:       []string{"HTTP client of the running service; never opens the data directory. Exit 0 success, 1 runtime error, 2 usage, 3 refused (precheck failed or campaign active), 4 any non-PASS terminal verdict (FAIL, INCONCLUSIVE, ERROR) with --wait."},
	},
	"campaign run": {
		usage:       "oscar-corrtest campaign run --server <url> [--token-file <file>] [options]",
		description: "Start the alerting campaign.",
		options:     append([]helpItem{{"--server <url>", "CorrTest base URL (required)."}, {"--token-file <file>", "Bearer token file, re-read per request; only for a server in --remote-mode bearer."}, {"--ca-file <file>", "CA bundle for the server certificate."}, {"--output <format>", "human or json."}}, []helpItem{{"--scenario <id@version>", "Scenario: alerting-day@v1 (default), alerting-day@v2 (v1 plus the AT&T shape: standing repeats and a forced breaker window), alerting-day-smoke@v1 (10-minute live smoke, never comparable) or alerting-day-smoke@v2 (14-minute smoke of the v2 facets), delivery-retry@v1 (25-minute isolation test of the delivery re-publish loop: a dead webhook target during a notifier backlog), resend-only@v1 (52-minute isolation of the four v1 resend policies against a 5/s lane) or functional@v1 (67-minute check of every functional lane at once under a 5/s base load: tickets, correlation, resend, fingerprint policy), functional-burst@v1 (functional@v1 with a 5-minute 12.5/s spike at T+25; half-scale of the 32-core target) or functional-burst-full@v1 (10/s base with a 5-minute 25/s spike at T+25; the 32-core target). Qualification plans: alerting-day-control@v1, alerting-day@v3, alerting-day-smoke@v3, managed-alerts-smoke@v1. Mixed-load gate: alerting-day@v4 (150 minutes, every lane at once, then a 30-minute drain; total offered firing rate 5/s over all lanes, 10/s in 5-minute spikes at T+45 and T+105: worker lane 3.25/s (7.25/s in a spike), correlation documents 1/s (2/s in a spike, up to 64 in flight), resend cohorts 0.5/s, fingerprint rounds 0.25/s; resolves come on top; the scorecard reports offered posts per minute; also an escalation cohort, a homelab task run as fo-01 every minute from T+1 to T+145 (each run may take its 4-minute timeout inside the load window; every 5th request issues 3 runs at once; gated on 100% success and p95 at most 120 s; task requests are not alerts and are not in the offered rate) and alert reports at T+60 and T+120; the homelab pack's scheduled jobs FAIL the run if their failure rate during load rises more than 5 points over the 30 minutes before T0 or a job stops running, and are INCONCLUSIVE without that baseline) and alerting-day-smoke@v4 (the same lanes in about 15 minutes, a task every minute from T+1 to T+7 with one 3-run burst, never comparable). Moderate-load gate: alerting-day-3ps@v1 (v4 at a total offered firing rate of 3/s, 6/s in 1-minute spikes at T+45 and T+105, with v4's shares: worker lane 1.94/s (4.34/s in a spike), correlation 0.6/s (1.2/s in a spike), resend cohorts of 8 (0.31/s), fingerprint rounds of 9 a minute (0.15/s); v4's task lane, reports, homelab gate, pre-checks and limits; the offered-rate check judges 3/s and 6/s; not comparable with v4), alerting-day-3ps-smoke@v1 (alerting-day-smoke@v4 at 3/s and 6/s spikes, never comparable), alerting-day-3ps@v2 (v1 with correlation documents paced so each minute lands within about 2-3 alerts of its plan, plus a maintenance-mode lane: fo-01 creates a campaign maintenance pattern, template and a 5-minute alerthistory window at T+70, and probes must read suppressed with the window marker and stay unticketed inside it, controls and later probes unaffected; needs manage:maintenance-windows for fo-01, pre-check B16) alerting-day-3ps-smoke@v2 (the smoke with the same pacing and a 3-minute window at T+8, never comparable), alerting-day-3ps@v3 (v2 with server-style source labels on ct-srv-NN / 198.51.100.x, the Alert View Source and Source IP filters in the front office, latency and exactness gated, and a receivers lane: a probe every 30 s through the webhook, SNMP trap and SMTP receivers, each in History within 60 s; pre-check B17, CORRTEST_SNMP_COMMUNITY on the controller) and alerting-day-3ps-smoke@v3 (the v2 smoke with the same facets, never comparable)."}, {"--managed-share <fraction>", "Mixed V3 only. 0.10 means 10% of planned baseline plus mixed TL1 source posts during load, including clears."}, {"--comparison-role <role>", "pre_change_control, post_change_control, configured_policy_reference or configured_policy_candidate."}, {"--target-build <id>", "Immutable OSCAR build manifest identifier for a full qualification run."}, {"--corrtest-build <id>", "CorrTest binary identifier for a full qualification run."}, {"--workload-config <digest>", "Frozen workload configuration digest for a full qualification run."}, {"--release <label>", "OSCAR release under test, YY.M.P or YY.M.P-rcN; a label that does not parse refuses the run. When the run finishes, CorrTest saves the newest passing run of the same scenario version, target and observer configuration on the highest lower release as its baseline, or shows no baseline."}, {"--skip-lane <lane>", "Switch a lane off for this run; repeatable. alerting-day@v4, alerting-day-3ps@v1, @v2 and @v3 and their smokes accept report (the 3ps v2 and v3 scenarios maintenance: no maintenance objects are created, B16 is skipped; the 3ps v3 scenarios receivers: no Mapping is installed and no probe sent, B17 is skipped): for report, no alert report is requested, pre-check B13 is advisory and reported as skipped, the scorecard marks the lane skipped (by option), never a pass, and the run is not comparable. Default: every lane runs."}, {"--ack <ids>", "Comma-separated acknowledged warnings, e.g. A1,A3."}, {"--run-by <who>", "agent or human (default human)."}, {"--wait", "Poll every 10s until the campaign finishes."}}...),
		examples:    []string{"oscar-corrtest campaign run --server https://mini:8443 --token-file ./token --ack A1,A3 --wait"},
		notes:       []string{"HTTP client of the running service; never opens the data directory. Exit 0 success, 1 runtime error, 2 usage, 3 refused (precheck failed or campaign active), 4 any non-PASS terminal verdict (FAIL, INCONCLUSIVE, ERROR) with --wait."},
	},
	"campaign status": {
		usage:       "oscar-corrtest campaign status [<id>] --server <url> [--token-file <file>] [options]",
		description: "Show one campaign, or list recent campaigns (ID, scenario, status, verdict, start), newest first.",
		options:     append([]helpItem{{"--server <url>", "CorrTest base URL (required)."}, {"--token-file <file>", "Bearer token file, re-read per request; only for a server in --remote-mode bearer."}, {"--ca-file <file>", "CA bundle for the server certificate."}, {"--output <format>", "human or json."}}, []helpItem{{"--limit <n>", "Campaigns to list without an id, 1-100 (default 20)."}, {"--offset <n>", "Newest campaigns to skip without an id, for the next page (default 0)."}}...),
		examples:    []string{"oscar-corrtest campaign status --server https://mini:8443 --token-file ./token"},
		notes:       []string{"HTTP client of the running service; never opens the data directory. Exit 0 success, 1 runtime error, 2 usage, 3 refused (precheck failed or campaign active), 4 any non-PASS terminal verdict (FAIL, INCONCLUSIVE, ERROR) with --wait."},
	},
	"campaign stop": {
		usage:       "oscar-corrtest campaign stop <id> --server <url> [--token-file <file>] [options]",
		description: "Stop an active campaign.",
		options:     append([]helpItem{{"--server <url>", "CorrTest base URL (required)."}, {"--token-file <file>", "Bearer token file, re-read per request; only for a server in --remote-mode bearer."}, {"--ca-file <file>", "CA bundle for the server certificate."}, {"--output <format>", "human or json."}}, []helpItem{}...),
		examples:    []string{"oscar-corrtest campaign stop cmp_1 --server https://mini:8443 --token-file ./token"},
		notes:       []string{"HTTP client of the running service; never opens the data directory. Exit 0 success, 1 runtime error, 2 usage, 3 refused (precheck failed or campaign active), 4 any non-PASS terminal verdict (FAIL, INCONCLUSIVE, ERROR) with --wait."},
	},
	"campaign compare": {
		usage:       "oscar-corrtest campaign compare <candidate-id>... --reference-run <id> --mode <mode> --scenario-hash <hash> --server <url> [--token-file <file>] [options]",
		description: "Compare completed campaigns against the median of explicitly selected references.",
		options:     []helpItem{{"--reference-run <id>", "Reference campaign ID, repeatable up to three."}, {"--mode <mode>", "control_before_after or configured_policy."}, {"--scenario-hash <hash>", "Expected common workload hash."}, {"--server <url>", "CorrTest base URL (required)."}, {"--token-file <file>", "Bearer token file, re-read per request; only for a server in --remote-mode bearer."}, {"--ca-file <file>", "CA bundle for the server certificate."}, {"--output <format>", "human or json."}},
		examples:    []string{"oscar-corrtest campaign compare cmp_after --reference-run cmp_before --mode control_before_after --scenario-hash <hash> --server https://mini:8443 --token-file ./token"},
		notes:       []string{"A single reference is provisional. A missing baseline or invalid flags exits 2. A rejected comparison or server failure exits 1."},
	},
	"campaign cleanup": {
		usage:       "oscar-corrtest campaign cleanup <id> --server <url> [--token-file <file>] [options]",
		description: "Re-run restore for the open mutations of a completed campaign.",
		options:     append([]helpItem{{"--server <url>", "CorrTest base URL (required)."}, {"--token-file <file>", "Bearer token file, re-read per request; only for a server in --remote-mode bearer."}, {"--ca-file <file>", "CA bundle for the server certificate."}, {"--output <format>", "human or json."}}, []helpItem{}...),
		examples:    []string{"oscar-corrtest campaign cleanup cmp_1 --server https://mini:8443 --token-file ./token"},
		notes:       []string{"Refused while any campaign is active. Verifies and closes the campaign's incidents, then restores each open mutation with read-back; the verdict never changes, the cleanup status may move from DIRTY to CLEAN. Exit 0 CLEAN, 1 runtime error, 2 usage, 3 refused, 4 cleanup still not CLEAN."},
	},
	"campaign export": {
		usage:       "oscar-corrtest campaign export <id> --output-file <zip> --server <url> [--token-file <file>] [options]",
		description: "Download the evidence bundle of a completed campaign.",
		options:     append([]helpItem{{"--server <url>", "CorrTest base URL (required)."}, {"--token-file <file>", "Bearer token file, re-read per request; only for a server in --remote-mode bearer."}, {"--ca-file <file>", "CA bundle for the server certificate."}, {"--output <format>", "human or json."}}, []helpItem{{"--output-file <zip>", "New zip destination (required)."}}...),
		examples:    []string{"oscar-corrtest campaign export cmp_1 --output-file ./c.zip --server https://mini:8443 --token-file ./token"},
		notes:       []string{"HTTP client of the running service; never opens the data directory. Exit 0 success, 1 runtime error, 2 usage, 3 refused (precheck failed or campaign active), 4 any non-PASS terminal verdict (FAIL, INCONCLUSIVE, ERROR) with --wait."},
	},
	"export": {
		usage:       "oscar-corrtest export <run-id> --output <zip-path> [options]",
		description: "Create a new evidence ZIP for one saved run and print its SHA-256 digest, or a self-contained HTML report with --format html.",
		options:     append(commonHelpOptions(), helpItem{"--output <path>", "New evidence ZIP or HTML destination (required)."}, helpItem{"--format <format>", "zip (default) or html."}),
		examples:    []string{"oscar-corrtest export crt_0123456789 --output ./corrtest-evidence.zip", "oscar-corrtest export crt_0123456789 --format html --output ./corrtest-report.html"},
	},
	"verify-bundle": {
		usage:       "oscar-corrtest verify-bundle <zip-path> [options]",
		description: "Verify the integrity and manifest of an exported corrtest evidence bundle.",
		options:     commonHelpOptions(),
		examples:    []string{"oscar-corrtest verify-bundle ./corrtest-evidence.zip"},
	},
	"backup": {
		usage:       "oscar-corrtest backup --output <path> [options]",
		description: "Create a consistent backup of the local corrtest SQLite database.",
		options:     append(commonHelpOptions(), helpItem{"--output <path>", "Backup database destination (required)."}),
		examples:    []string{"oscar-corrtest backup --output ./corrtest-backup.db"},
	},
}

func commonHelpOptions() []helpItem {
	return []helpItem{
		{"--config <path>", "Configuration file path."},
		{"--data-dir <path>", "Local state directory."},
	}
}

func planOrRunHelp(name, description string) helpTopic {
	topic := helpTopic{
		usage:       fmt.Sprintf("oscar-corrtest %s <builtin:pattern|scenario-file> --target <id> --pipeline-mode <mode> [options]", name),
		description: description,
		options: append(commonHelpOptions(),
			helpItem{"--target <id>", "Configured target ID (required)."},
			helpItem{"--pipeline-mode <mode>", pipelineModeValues + " (required)."},
			helpItem{"--output <format>", "Output format: human or json (default human)."},
		),
		examples: []string{
			"oscar-corrtest scenario list",
			fmt.Sprintf("oscar-corrtest %s builtin:flood --target tgt_lab --pipeline-mode phase_b_dispatch", name),
			fmt.Sprintf("oscar-corrtest %s scenario.yaml --target tgt_lab --pipeline-mode phase_b_dispatch --output json", name),
		},
		notes: []string{"Use 'plan' before 'run' to inspect the proposed OSCAR mutations and maximum duration."},
	}
	if name == "run" {
		topic.options = append(topic.options,
			helpItem{"--detach", "Start the run in the running service, print its ID and exit 0; follow it with 'runs watch'."},
			helpItem{"--client-request-id <id>", "With --detach: a retried start with the same ID returns the existing run."},
		)
		topic.notes = append(topic.notes, "Exit status: 0 PASS/SKIPPED, 1 FAIL, 2 INCONCLUSIVE, 3 execution error, 4 cleanup dirty/unknown.")
	} else {
		topic.notes = append(topic.notes, "Exit status 3 means a source, compilation, or execution-contract error.")
	}
	return topic
}

func retentionHelp(action string) helpTopic {
	usage := fmt.Sprintf("oscar-corrtest retention %s --before <RFC3339> [options]", action)
	description := "List cleanup-safe terminal runs created before the UTC cutoff without deleting them."
	options := append(commonHelpOptions(),
		helpItem{"--before <RFC3339>", "Select runs created before this timestamp (required)."},
		helpItem{"--output <format>", "Output format: human or json (default human)."},
	)
	if action == "apply" {
		usage = "oscar-corrtest retention apply --before <RFC3339> --yes [options]"
		description = "Delete cleanup-safe terminal runs created before the UTC cutoff."
		options = append(options, helpItem{"--yes", "Confirm retention deletion."})
	}
	return helpTopic{
		usage:       usage,
		description: description,
		options:     options,
		examples:    []string{fmt.Sprintf("oscar-corrtest retention %s --before 2026-08-01T00:00:00Z%s", action, map[bool]string{true: " --yes"}[action == "apply"])},
	}
}

func helpRequest(args []string) (string, bool) {
	if len(args) == 0 {
		return "", true
	}
	if args[0] == "help" {
		if len(args) == 1 || (len(args) == 2 && (args[1] == "--help" || args[1] == "-h")) {
			return "", true
		}
		return strings.Join(args[1:], " "), true
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		return "", true
	}
	last := args[len(args)-1]
	if last == "--help" || last == "-h" {
		return strings.Join(args[:len(args)-1], " "), true
	}
	if len(args) == 2 && args[1] == "help" {
		return args[0], true
	}
	return "", false
}

// HandleHelp renders a help request before process-level configuration,
// logging, runtime, or service initialization occurs.
func HandleHelp(stdout, stderr io.Writer, args []string) (bool, int) {
	path, requested := helpRequest(args)
	if !requested {
		return false, 0
	}
	app := &App{stdout: stdout, stderr: stderr}
	return true, app.runHelp(path)
}

func (a *App) runHelp(path string) int {
	path = strings.Join(strings.Fields(path), " ")
	topic, ok := helpTopics[path]
	if !ok {
		fmt.Fprintf(a.stderr, "unknown help topic %q\n", path)
		parent := ""
		parts := strings.Fields(path)
		if len(parts) > 1 {
			candidate := strings.Join(parts[:len(parts)-1], " ")
			if _, exists := helpTopics[candidate]; exists {
				parent = candidate
			}
		}
		if parent == "" {
			fmt.Fprintln(a.stderr, "Run 'oscar-corrtest --help' to list commands.")
		} else {
			fmt.Fprintf(a.stderr, "Run 'oscar-corrtest %s --help' to list valid actions.\n", parent)
		}
		return 2
	}
	writeHelpTopic(a.stdout, path, topic)
	return 0
}

func (a *App) commandUsageError(path, message string) int {
	fmt.Fprintln(a.stderr, message)
	fmt.Fprintf(a.stderr, "Run 'oscar-corrtest %s --help' for usage.\n", path)
	return 2
}

func writeHelpTopic(output io.Writer, path string, topic helpTopic) {
	if path == "" {
		fmt.Fprintln(output, "OSCAR Test Console")
	} else {
		fmt.Fprintf(output, "oscar-corrtest %s\n", path)
	}
	fmt.Fprintf(output, "\nDescription:\n  %s\n", topic.description)
	fmt.Fprintf(output, "\nUsage:\n  %s\n", topic.usage)
	writeHelpItems(output, "Commands", topic.commands)
	writeHelpItems(output, "Options", append(topic.options, helpItem{"-h, --help", "Show help for this command."}))
	if len(topic.examples) > 0 {
		heading := "Examples"
		if path == "" {
			heading = "Getting started"
		}
		fmt.Fprintf(output, "\n%s:\n", heading)
		for _, example := range topic.examples {
			fmt.Fprintf(output, "  %s\n", example)
		}
	}
	if len(topic.notes) > 0 {
		fmt.Fprintln(output, "\nNotes:")
		for _, note := range topic.notes {
			fmt.Fprintf(output, "  %s\n", note)
		}
	}
}

func writeHelpItems(output io.Writer, heading string, items []helpItem) {
	if len(items) == 0 {
		return
	}
	width := 0
	for _, item := range items {
		if len(item.name) > width {
			width = len(item.name)
		}
	}
	fmt.Fprintf(output, "\n%s:\n", heading)
	for _, item := range items {
		fmt.Fprintf(output, "  %-*s  %s\n", width, item.name, item.description)
	}
}

func installedPackHelp(action string) helpTopic {
	return helpTopic{
		usage:       "oscar-corrtest test-pack " + action + " --manifest <kit/manifest.json> --manifest-sha256 <pin> --installation <original-dir> --ownership <declaration.json> --api-base <original-base> --target <API-ID> --receiver-target <receiver-ID> [options]",
		description: map[string]string{"plan": "Validate original kit and installation snapshots offline; no runtime, configuration, credential resolution or network. This is not scenario PASS.", "run": "Execute only the verified kit's fifteen initial Flood inputs through the original receiver; evaluate public identity and audit-only scope."}[action],
		options: append(commonHelpOptions(), []helpItem{
			{"--manifest <path>", "Required exact manifest.json in the verified kit directory."},
			{"--manifest-sha256 <pin>", "Required independently trusted lowercase SHA256; no automatic pin adoption."},
			{"--installation <directory>", "Required original completed installer journal and copied kit."},
			{"--ownership <file>", "Required original operator declaration; regular non-symlink file at most64KiB."},
			{"--api-base <base>", "Required exact recorded root or /ext/mw base; no fallback or canonicalization."},
			{"--target <ID>", "Required stored API target ID; run verifies the original binding."},
			{"--receiver-target <ID>", "Required stored receiver target ID (root or /webhookreceiver); no direct API bypass."},
			{"--output <format>", "human or json (default human)."},
		}...),
		notes: []string{"Continuous exclusive target/config/process ownership is operator-declared and remains required through export; artifacts do not prove it.", "Plan accepts --config/--data-dir but never reads configuration or opens runtime. Run uses existing stored credential references and TLS policy; no credential/HTTP override flags.", "No arbitrary scenario, resume, auto retry, install mutation or source clear. Ordinary notifications require controlled lab destinations.", "Exit codes:0 PASS/SKIPPED,1 FAIL,2 INCONCLUSIVE or usage,3 execution/verification error,4 DIRTY/UNKNOWN cleanup (including audit PASS).", installedPackCoverage},
	}
}
