# Changelog

## Unreleased

- Runs dashboard (OSC-498): `/campaigns/dashboard` and `GET /api/v1/campaign/dashboard` show a release's suite and scenario results next to their baselines, a scenario or suite trend of verdict, duration and tracked metrics (scorecard headlines and OSC-484 per-service peaks), pass rate per feature area from the new optional scenario `tags`, and the most-failing checks with their targets. `target`, `trigger` and `run_by` filter every view. Built-in scenarios carry no tags yet and show as `untagged`.

- Step executor for campaign scenarios (OSC-492, migration 0019 widens the mutation journal kinds, additive). Step-only scenarios run setup, checks (`during`/`after`) and always teardown, without the beast01 worker, sink, SNOW or probe; a service missing those files now starts and refuses only lane campaigns. Typed steps, a guarded `api-call`, journal-before-send with owned-identity reconciliation (CLEAN only when verified), sanitized and bounded step evidence, `between` gap checks, global-setting save/restore with read-back evidence, and the shipped `resend-policy@v1` scenario. Owned step-only runs now share a target on the real engine (OSC-494 AC-2). Scenarios with both lanes and steps run setup before the lanes, `during` checks while they run, `after` checks and teardown once they drain, before lane cleanup.

- Read-only performance monitors during campaign runs (OSC-484). While a run is active CorrTest samples per-container CPU and memory and Celery queue depth through the forced-command target probe every 30 s (scenario `monitors.interval`); a failed read is a gap. Limits carry a severity (`fail`/`warn`, defaults: memory fail, others warn) and a window of consecutive samples (default 3). A sustained `fail` breach FAILs the run with metric, start and overshoot; a `warn` breach is reported only. More than 20% missing samples makes the monitor verdict INCONCLUSIVE without changing the run verdict; a probe without the new sections reports NOT_AVAILABLE. Target defaults live in the campaign config (`Monitors`), scenario files may override them; the scorecard records the effective limits with their source, a per-service peak/p95/mean summary, and runs with different effective limits are not compared. Raw samples go to `<campaign>.monitors.jsonl` in the campaign report directory. Needs the homelab probe update.

- Detached runs for agents (OSC-495). `run ... --detach [--client-request-id <id>] --output json` starts the run in the service and prints its ID; a retry with the same client request ID returns the existing run. `runs watch <id>` follows a service run, reconnects after a dropped connection and exits with a documented code per terminal state (0 only on PASS).

- Release labels, automatic baselines, favorites and saved suites for campaigns (OSC-497, migration 0017, additive). `campaign start --release YY.M.P[-rcN]` labels a run and refuses a label that does not parse; a finished run saves its scenario baseline (or `no baseline`), which can be pinned at scenario or qualification level and is rejected with the reason when incompatible. Label corrections are audited and never rewrite reports. Starred scenarios lead the Campaigns page with a one-click pre-check. Suites run frozen members in order with one verdict and a comparison with the previous compatible suite run.

- Saved campaign scenarios are immutable versions in the ledger (OSC-491, migration 0016, additive). `scenario import <file>` with a `CampaignScenario` file stores it under its `id` as the next version, with the correlation documents its references resolved to; identical bytes add no version. `scenario export <name>[@N]` writes the stored file byte for byte. `campaign start --scenario <name>[@N]` runs a saved version through the normal admission path as custom (never qualification-comparable) unless it evaluates to exactly a frozen built-in; it is refused if a reference no longer resolves to the saved document. Every campaign records its scenario version and version hash.

- The CorrTest service owns runs (OSC-493). `run`, `runs list|show` and the new `runs stop` call the service's `/api/v1/runs` API while it runs and never open the ledger; without a service, `run` executes standalone only when no target reservation or unfinished campaign is pending. Campaigns and correlation runs hold a target reservation (migration 0015, additive) from admission until verified cleanup. Campaign recovery tears down only after the worker fences the lane; every lane Start carries the worker boot identity recorded before dispatch, a worker refuses a Start for another boot or a fenced lane, and refuses resolve-all for a lane recorded against another target. Unconfirmed recovery keeps cleanup `UNKNOWN` and the reservation, and is retried. Deploy the controller and the beast01 worker together.

- Add a read-only Elastic (Kibana Cases) ticket backend to targets (OSC-478). `target add --ticket-backend elastic` stores a URL, CA and API-key reference; `doctor` reports whether the Cases API is reachable and readable; `ticket case` finds the case by OSCAR ticket ID or alert fingerprint and shows title, status, severity, comments and timestamps, or exits 4 with the last query. Only GET requests are sent. Adds migration 0014 (`targets.ticket_backend_json`).

- Avoid redundant fan-in polls after the next burst's predecessor proof succeeds, while retaining fixed schedules, strict observation deadlines and the two-second send cutoff. Document the bounded mutable-state observation gap and keep fixture hold validation unchanged (OSC-419).

- Count collection time within fan-in observation polling intervals while preserving serial queries, fixed offers and strict predecessor-proof deadlines (OSC-419).

- Compare aged fan-in fixture environments across fresh authenticated observations using the complete semantic publication, while validating original digests and full report bindings; retain policy, build, runtime, configuration and freshness drift gates (OSC-419).

- Keep the repeated-alert integration test within its delayed subprocess fixture capacity while retaining the full receipt observation window and independent slow-sender rejection coverage (OSC-409).

- Run repeated-alert Python fixture tests in temporary directories without writing bytecode, preserving the standalone source-input boundary check after CI tests (OSC-409).

- Corrected the repeated-alert progress oracle: duplicate native episodes need not increment occurrence counts. Operator-only receipt sampling now requires fresh run-bound hot/control evidence, rejects database restarts and pre-hold increments, and leaves insufficient windows inconclusive. Added read-only sampler/submission helpers; short native repeat routing remains an explicit isolated-target setup step.

- Added an operator-assisted repeated-alert SNMP workload (OSC-409): 1/10/100 fixed hot identities, ten unaged controls and holds up to six hours. The run primes exact History rows, pauses for an isolated-database receipt fixture, and accepts a single run-bound resume after writers restart. It pins the seeded History/native identities and checks completed ordinary receipt progress in fixed observation windows and reconciles final cleanup; existing mixed-lifecycle defaults are unchanged.
- Packages `scripts/hot_receipt_fixture.py` and the [repeated-alert runbook](docs/repeated-alert-load.md). The operator-only helper creates deterministic ordinary receipts on the hot rows and synthetic older resolved predecessors, plus optional background receipts, without giving CorrTest database credentials. It requires explicit isolated-target/writer-stop attestations and an owner-only MySQL defaults file. Converted SQL literals explicitly use OSCAR’s `utf8mb4_unicode_ci` collation to support MySQL clients with a different default. No production migration or automatic deployment is involved; fixture data remains until the disposable target is reset.
- A scenario PASS is not full delivery or capacity qualification. Exact downstream delivery-ID replay, real clear/refire races, external queue/UI/transaction metrics and the old/new multi-hour campaign remain qualification work. UDP sends are not counted as acknowledged History writes.

- Add `history-qualify guard-plan` for three bounded ordinary-source guard cases (OSC-419). Dependent offers require retained History and native terminal checkpoints; offline replay rejects changed checkpoints and unexpected callback outcomes while preserving separate cleanup evidence. Existing lifecycle and fan-in formats remain unchanged. No OSCAR schema or runtime configuration change. Live qualification requires distinct native callbacks to reach History; source suppression remains INCONCLUSIVE. See `docs/history-guard-variants.md`.

- Add a closed `history-qualify fanin-plan` workload for repeated writes to shared History rows (OSC-419). Four native severity variants must prove common History ownership before bounded bursts; reports separate firing writes, guarded receipts, fixed-window rates and all-variant cleanup. Existing lifecycle plans remain compatible. Operator routing and external cleanup are required; no OSCAR runtime, schema or service credential change. See `docs/qualification/history-fanin.md`.

- Correct `history-qualify` evidence collection for intentionally guarded/echo History receipts whose native binding is NULL (OSC-419). Validate their retained callback source-command identity and digest chain, preserving separate cleanup and coverage results. Existing bound receipt evidence remains readable; no OSCAR writer or schema changes.

- Add the operator-only `history-qualify` CLI for repeated-clear, guarded timeout and echo History qualification (OSC-419). It records finite ordinary webhook offers, validates read-only native/History receipt evidence, and exports CorrTest bundles with separate functional, cleanup and capacity results. External operator cleanup is required; the observation command never resends. No service credential, scenario, database schema or migration change. See `docs/qualification/history-lifecycle.md`.

- Plans moved to `cmetech/oscar-plans` (OSC-358). `docs/superpowers/`, `.superpowers/` and `.planning/` are removed and archived at `archive/oscar-corrtest/`; `docs/superpowers/README.md` points there. Docs only; no build, runtime or deployment change.

- The queue drain gate judges queues through scrape gaps (OSC-232). Under 100% CPU the taskmanager
  exporter missed scrapes (camp_dee1740eb5ba2fa2: 75-165 s gaps on all 17 queue series), and the
  run-long coverage check skipped every queue as "queue series coverage". A queue is now judged
  when its depth and age series reach the run end; mid-run gaps affect only the sampled peaks, and
  `Queue.<q>.MaxGapSeconds` reports the longest unsampled stretch, edges included. The drain is
  timed from the start of the final idle stretch after the last resolve: a non-idle sample, or a
  sample after a gap over 60 s, restarts it, so an idle reading followed by a backlog is no longer
  a drain, and after a gap the drain time is an upper bound. No scenario, query-set or hash change.

- A guard trip or Stop no longer fails every capped resend policy (OSC-231). The resend phase read
  policy exhaustion only at its end, so a stop skipped the read, drain closed the cohort episodes,
  and scoring's live read (OSCAR lists only open episodes) said not exhausted
  (camp_dee1740eb5ba2fa2: R1, R3, R4, 24 cases). The status is now read on every path into drain,
  at once on a trip or stop. No scenario or hash change.

- Receivers lane probes are resolved in native Alertmanager (OSC-210). 7fccab6 closed them through
  OSCAR's alert endpoint, which resolves History but leaves native Alertmanager holding each probe
  active for its one-hour validity (camp_4c4bfcb45906a4a9: 48 active after a PASS and CLEAN
  cleanup). Each judged probe, and every probe of the run at the lane end, is now resolved through
  `/ext/alertmanager/api/v2/alerts` with the exact labels and startsAt OSCAR's
  `/api/v1/alerts/active-alerts` (source `alertmanager_native`) reports, re-read until none is left
  (2 minutes); probes left active make the Receivers section INCONCLUSIVE. Cleanup (and
  `campaign cleanup <id>` on a completed run) does the same and reports DIRTY when a probe stays
  active or the read fails. Pre-check B17 blocks while probes of an earlier campaign are active.
  No scenario or schema change: alerting-day-3ps@v3 and its smoke keep their hashes.

- New `alerting-day-3ps@v3` and `alerting-day-3ps-smoke@v3` (OSC-207): v2 plus three facets; every
  earlier scenario hash is pinned unchanged.
  - Server labels: worker alerts on `ct-srv-01..32`, correlation documents and receiver probes on
    `ct-srv-33..40`; each alert carries instance `ct-srv-NN.home.arpa:9100`, hostname `ct-srv-NN`,
    meta_hostname `ct-srv-NN.home.arpa` and meta_ipaddress `198.51.100.(10+NN)` (TEST-NET-2), so
    OSCAR's Alert View shows Source `ct-srv-NN` and Source IP the address (`alert_source.py`). The
    worker derives the labels from the instance, so a resolve rebuilt from the ledger matches.
  - Front office: `source_equals`, `source_contains`, `source_ip_startswith` (`198.51.100.1`) and
    `source_ip_notempty` through the `uisrc:` filters, window from T0, every status. Scorecard
    `SourceFilters`: p50/p95/p99 per action and `frontoffice.<action>.p95/.p99` at the front-office
    limits; FAIL on a returned row whose Source / Source IP (a port of OSCAR's derivation, pinned
    to its shared vectors) misses the filter, on an HTTP error answer other than 429, or on a
    `source_equals` count outside the campaign History rows of that server created by the end of the
    request and before its start less 30 s (in flight); 429, transport errors, rows without labels
    or no read-back are INCONCLUSIVE.
  - Receivers lane (`receivers` facet): the campaign installs a webhook profile `ct-rx-<token>` and
    a trap mapping `1.3.6.1.4.1.32473.7.1` (documentation enterprise; plain `put~` / `keep~`
    elements, no eval) through the mapping API, journalled (`rx_mapping`, SQLite migration 0013)
    and removed with read-back, then sends one probe each through the webhook profile route, an
    SNMPv2c trap to port 162 (community `CORRTEST_SNMP_COMMUNITY` from the controller environment)
    and plain SMTP to port 2526, every 30 s from T+2 to T+147 (smoke: 20 s, T+1 to T+10), not within
    30 s of a spike, not offered load. Rolling History reads judge each probe at first sighting:
    in History within 60 s, every label, Source, Source IP, severity warning, firing; 100% or
    FAIL. Scorecard `Receivers`; `--skip-lane receivers`.
  - New blocking pre-check B17 (scenarios with the lane): no campaign Mapping left (nor a mapping
    for the documentation enterprise), the webhook receiver answers its profile route (405 to a
    GET), the SMTP port answers 220/EHLO/QUIT, and the trap community is set (UDP is not checked).
  - Upgrade: the database migrates (0013); controller and worker must run the same build.

- New `alerting-day-3ps@v2` and `alerting-day-3ps-smoke@v2` (OSC-189); v1 stays as released.
  - Smoothed correlation pacing (`smoothCorrelationOffers`, off everywhere else): documents start
    so each minute T0-aligned lands on its plan plus the backlog clamped to 2, chosen from the next
    12 by the best fill, the oldest first once it has waited a minute. Engine synctest per minute
    T+5..T+144 on fake time: v1 36 -8/+7, v2 36 -2/+2 (totals exact), so a minute totals 177-183
    against the offered-rate check's 171-189; with every wake 3 ms late, as on a real clock,
    v2 stays within -3/+3 and 0.1% of plan (each minute is planned from its boundary). Live UNRUN. The smoke stays within -2/+2 per minute with an even mix
    (96 of 108 alerts: documents of 10 and 6 cannot fill 12 a minute evenly). No tolerance changed.
  - Maintenance-mode lane (`maintenance` facet): as fo-01, a campaign pattern (`campaign_maint`
    equals the run token), a template and a scheduled window for the alerthistory handler only
    (main T+70 for 5 minutes, smoke T+8 for 3), set up 4 (2) minutes before. Inside probes
    (create_ticket=snow) must read `suppressed` with `suppression_window=<cr>` and get no
    incident; non-matching controls and matching probes after the end must not; status reads
    scheduled, active, expired on time; an always-applied pattern in the enable answer FAILs and
    disables the window. Probes are judged by their History `createdAt` (processed after the end:
    not judged) and are not offered load. The window, template and pattern are journalled
    (`maint_window`, `maint_template`, `maint_pattern`; SQLite migration 0012) and removed with
    read-back (an expired window still holds its rules, so removal means OSCAR has no window).
    Scorecard `Maintenance` section; `--skip-lane maintenance`.
  - New blocking pre-check B16 (scenarios with the lane): fo-01 can read and manage maintenance
    (`manage:maintenance-windows`; a probe pattern is created and deleted), no always-applied
    pattern exists, and no campaign pattern, template or window remains.
  - Upgrade: the database migrates (0012 rebuilds campaign_mutations); older binaries do not know
    the new kinds. Controller and worker must run the same build.

- New `alerting-day-3ps@v1` (comparable) and `alerting-day-3ps-smoke@v1` (never comparable), OSC-184:
  `alerting-day@v4` and its smoke at a total offered firing rate of 3/s, and 6/s in 1-minute spikes
  (main: T+45 and T+105; smoke: T+4 and T+7). The main run keeps v4's shares: correlation 0.6/s
  (1.2/s in a spike), R1-R5 cohorts of 8 (0.31/s), fingerprint rounds of 9 a minute (0.15/s), every
  12th worker alert ticketed; the worker lane is 1.94/s (4.34/s in a spike). The smoke keeps smoke
  v4's controller lanes; its worker lane is 2.66/s (5.46/s). Phases, task lane, reports, homelab gate,
  pre-checks, limits and seed are v4's. Scenarios gain `offeredRate`/`offeredSpikeRate` (zero means
  v4's 5/s and 10/s), used to size the worker lane and by the per-minute offered-rate check; v4 and
  every older hash are unchanged. `campaign compare` refuses a 3ps run against v4 runs. Correlation
  offers vary by about one document per minute (36 -8/+7 at 0.6/s), so a 3ps minute can fall just
  outside the 5% offered-rate tolerance (INCONCLUSIVE, never FAIL). Live runs UNRUN.

- `alerting-day-smoke@v4` allows 8 correlation documents in flight (was 2), so its correlation share
  (0.2/s, 0.4/s in a spike) holds when OSCAR is slow and runs take up to 90 s, or 240 s for a
  ticketed run. Its second 1-minute spike moves from T+8 to T+7: cycling documents stop 4 minutes
  before the drain (T+8), so a T+8 spike never received its correlation share. Totals stay 5/s and
  10/s; the worker lane is unchanged (4.66/s, 9.46/s in a spike). The smoke hash changes (never
  comparable); `alerting-day@v4` is unchanged. Read the smoke correlation rate over T+1 to T+8.

- `campaign status` without an ID works however many campaigns exist: `GET /api/v1/campaign/runs`
  returns summaries (every campaign field except `Scorecard` and `Report`) 20 at a time, newest first,
  paged with `limit` (1-100) and `offset`; the CLI gains `--limit` and `--offset` and prints ID,
  scenario, status, verdict and start. Callers that read scorecards from the list must fetch
  `GET /api/v1/campaign/runs/{id}`; unparameterised list callers now get 20 runs, not 100. A
  campaign response over 16 MiB now fails with "response exceeds 16 MiB" instead of a decode error.
  Upgrade the server before relying on the new CLI.

- New `alerting-day@v4` (comparable) and `alerting-day-smoke@v4` (about 15 minutes, never
  comparable): the single-node mixed-load gate. Every lane runs at once for 150 minutes at a
  total offered firing rate of 5/s over all lanes (10/s in 5-minute spikes at T+45 and T+105),
  then a 30-minute drain. Correlation cycles set A and set B, up to 64 documents in flight paced to 1 alert/s (2/s in
  a spike, 20%), and tickets the synthetic parents of flood and threshold (campaign
  correlation runs no longer hold the runtime's run lock; each run's names carry its token); the fingerprint lane runs a verified round every minute under one
  scoped policy (15 posts a minute, paced); R1-R4 plus an R5 escalation cohort (critical after 4 minutes, a new episode
  every 15 minutes, posted through native Alertmanager because escalation acts on native
  episodes) are scored, the latter per episode from sink receipts; a homelab task runs
  through the task API every minute (v4 T+1 to T+145, smoke T+1 to T+7; every 5th request 3 runs at once, each with its own `Idempotency-Key`; gated on success and p95) and the homelab pack's scheduled jobs FAIL the run if their failure rate during load rises more than 5 points over the 30 minutes before T0 or a job stops (OSC-156); alert reports at T+60 and
  T+120 are read back from object storage and gated on History p95 while they run. v4
  paces cohort and fingerprint posts so no minute exceeds the budget, reports offered posts per
  minute by lane and is INCONCLUSIVE when a minute exceeds it by more than 5%. New blocking
  v4 pre-checks: B12 (RESEND_SCHEDULE_ENABLED), B13 (alert report approved), B14 (fingerprint
  policies commissioned) and B15 (one run of the homelab task succeeds as fo-01). `--skip-lane report` switches the report
  lane off for one run: B13 reads skipped, the scorecard marks the lane "skipped (by option)" and
  the run is not comparable. The worker must run the same
  build (BaselineSpec gained `bursts`). Older scenario hashes are unchanged. Live runs UNRUN.

- Source `39fae89` removes a duplicate standard-library import from the managed escalation smoke. Build and behavioral qualification remain UNRUN.

- Source `21796ca` checks normal routing scope for escalations and supports a commissioned
  Major-A/Critical-B case inside `managed-alerts-smoke@v1`. Set `ManagedTL1.CrossRouteReceiver`
  after installing both controlled routes. Standard smoke records the case as uncommissioned.
  Rebuild CorrTest and retain the distinct case evidence after the combined platform patch.
  Functional and load qualification are UNRUN.

- CorrTest reads the original receiver ID from the signed History write
  binding when qualifying managed rate and sustained deliveries. This lets
  a coalesced notification match its original source variant and receiver.
  Source `c4c82f0` requires no schema migration. Rebuild CorrTest before
  running the managed mixed qualification scenarios.

- CorrTest reconciles ordinary native delivery to per-route decisions, actual
  outbound attempts and each source episode, including attempts that produced
  no sink receipt. Mixed smoke needs the ordinary route/attempt projection.
  Full control and mixed qualification additionally need per-attempt SQL/HTTP
  spans. Managed-only smoke remains usable independently. Regenerate older
  companion exports to the contract in the OSCAR qualification guide before
  comparing new runs. Source \`5af1a89\` adds per-offer load coverage, original
  managed child and final-drain checks, oracle-based timer percentiles and
  separate source, physical-request and member counts. No database migration.

- CorrTest enables the dedicated TL1 managed smoke, mixed V3 smoke, same-work
  ordinary control and 150-minute mixed V3 qualification selectors. Mixed runs
  accept `--managed-share` as a fraction and compare the persisted effective
  scenario. The score records separate source, episode, physical receipt and
  provider evidence, per-segment closure, queue drain and cost observations.
  Full comparable runs need a commissioned independent per-run trace in the
  optional `NativeObserverDir`. Missing or sampled evidence prevents full
  qualification. Comparison reports `Items[].RunID` and exits 4 on a measured
  latency regression or failing candidate. No database migration is required.

- CorrTest reconciles managed manual and bulk resends from the original
  callback child receipts. A confirmed sink notification and a definitively
  skipped ALERTHISTORY ticket can qualify together. Missing or ambiguous
  children remain owned during cleanup. A missing operator session leaves
  signed resend recovery pending while other original receipts can settle.
  Operators need MySQL 8+ for the bounded receipt projection. The existing
  read-only grants cover it. No migration or configuration change is required.

- CorrTest managed qualification now checks the original source variant,
  controlled receiver, pinned policy revision, dispatch interval and physical
  provider receipt for timed actions. The run-owned silence and inhibitor
  companions and post-acknowledgement repeat use the same commissioned path.
  The dedicated and mixed V3 smoke plans reserve 20 minutes of load. Legacy
  scenarios and both 150-minute qualification windows retain their durations.
- Managed evidence exports an allowlisted History and label projection.
  Cleanup retains unresolved original requests and provider targets across
  reruns. Operators need the additional read-only workflow, actor audit and
  policy revision grants, scoped native silence access for the full configured
  campaign, a commissioned inhibitor rule and a functioning test PDI. See
  [Managed source campaigns](docs/managed-native-campaign.md). No database
  migration is required. The new scenarios retain their execution guards.

- Native campaign plans now drive isolated TL1 device traffic through a real
  probe and named receiver. The managed smoke uses native source observations,
  signed operator actions and independent provider receipts. The mixed plan
  adds background device traffic and a repeat-only and escalating episode for
  every ten-minute segment while retaining the ordinary workload.
- Operators running managed campaigns need a commissioned test Connection,
  a protected test operator session and read-only MySQL receipt access.
  See [Managed source campaigns](docs/managed-native-campaign.md) for the
  config fields, exact permissions and source-owned cleanup. The new scenarios
  remain gated until the integrated scorecard is complete. Existing campaign
  selectors and database schemas require no migration.

- CorrTest registers frozen 150-minute ordinary control and configured-policy
  plans, a mixed smoke, and a dedicated managed TL1 smoke. The new plans
  await native ingress and evidence support. Existing scenario hashes stay
  frozen.
- Campaign comparison now requires explicit reference IDs, a comparison mode,
  and a common scenario hash. Full qualification runs record build and
  workload configuration provenance in campaign status and evidence bundles.
- Existing comparison scripts must supply `--reference-run`, `--mode` and
  `--scenario-hash`. Older runs without the required recorded evidence are
  ineligible. The change uses the existing campaign event store and requires
  no database migration.
