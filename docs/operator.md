# Operator guide

The harness is a single CGO-free executable with embedded UI assets and a local SQLite database. Keep the state directory on a local filesystem. Back up both `corrtest.db` and any `runs/` evidence directories, or export individual terminal runs as portable ZIP bundles.

## Target and preflight

Store only a credential reference:

```bash
export OSCAR_API_KEY='...'
oscar-corrtest target add --name lab-a --url https://oscar.example/ext/mw --credential-env OSCAR_API_KEY
oscar-corrtest doctor --target <target-id> --pipeline-mode phase_b_dispatch
```

Until OSCAR exposes pipeline mode publicly, `publication_disabled`, `phase_a_audit_only`, and `phase_b_dispatch` are operator declarations captured in each run. Only Phase B can prove synthetic-parent and notifier outcomes. Doctor validates a real rule payload, injects one diagnostic alert, resolves its OSCAR fingerprint from history, and verifies every reserved label before any temporary rule is created.

The `public-v1` profile targets OSCAR's external middleware root (normally
`/ext/mw`) and sends the referenced credential using OSCAR's `X-API-Key`
contract. Pointing the harness at an internal service URL bypasses the external
authentication/RBAC surface and is not a valid production qualification.

### Ticket backend (Elastic Cases)

A target can carry a read-only ticket backend so CorrTest can confirm the case
OSCAR opened really exists. Only `elastic` (Kibana Cases) is supported. Store a
reference to a Kibana API key that can read cases; CorrTest never prints it and
sends only GET requests.

```bash
export KIBANA_API_KEY='...'
oscar-corrtest target add --name lab-a --url https://oscar.example/ext/mw --credential-env OSCAR_API_KEY \
  --ticket-backend elastic --ticket-url https://kibana.example:5601 --ticket-credential-env KIBANA_API_KEY --ticket-ca-file /etc/ssl/lab-ca.pem
oscar-corrtest doctor --target <target-id> --pipeline-mode phase_a_audit_only   # adds a "Ticket backend" line
oscar-corrtest ticket case --target <target-id> --ticket-id <oscar-ticket-id> --wait 2m
oscar-corrtest ticket case --target <target-id> --fingerprint <alert-fingerprint> --output json
```

OSCAR's ticket ID is the Kibana case ID. A fingerprint lookup searches case
titles and descriptions and takes the newest match. If nothing matches within
`--wait`, the command exits 4 and prints the last query it sent.

## Run and evidence

```bash
oscar-corrtest scenario list
oscar-corrtest plan builtin:flood --target <target-id> --pipeline-mode phase_b_dispatch
oscar-corrtest run builtin:flood --target <target-id> --pipeline-mode phase_b_dispatch
oscar-corrtest runs list --pattern flood
oscar-corrtest export <run-id> --output ./evidence.zip
oscar-corrtest verify-bundle ./evidence.zip
oscar-corrtest export <run-id> --format html --output ./report.html
```

`--format html` writes one self-contained HTML file (verdict, per-case results and timings, cleanup status) that can be opened or attached.

To post one Slack line (run ID, scenario, verdict, duration) when each run finishes, set `OSCAR_CORRTEST_SLACK_WEBHOOK_REF` to a reference to the incoming-webhook URL: `env:NAME`, `file:/path/to/url` or `systemd:NAME` (resolved from `CREDENTIALS_DIRECTORY`), the same forms as target credentials. The URL itself is never logged or written to reports or bundles. A campaign posts exactly one line when it reaches a terminal state (`CorrTest campaign <id> (<scenario>): <verdict> in <duration>`); its child correlation runs never post. A failed post is logged as `slack notification failed` and leaves the run or campaign verdict and cleanup unchanged.

`PASS` and cleanup status are independent. A cleanup-dirty run exits with code 4 and remains available for `oscar-corrtest cleanup retry <run-id>`. Retry reads the exact returned rule ID and verifies full run ownership before deletion. Manual deletion requires an exact terminal run ID, verified artifacts, clean/not-required cleanup, and `--yes`.

For a release qualification against a disposable Phase-B OSCAR deployment,
use the separately gated procedure in [live-qualification.md](live-qualification.md).

The CorrTest service owns runs (OSC-493). While it runs, `run`, `runs list`,
`runs show` and `runs stop` are clients of its API at the configured listen
address (`/api/v1/runs`) and never open the ledger, so a run started from the
CLI, the UI or an agent can be stopped from any of them. If another process
holds the state directory but no service answers, these commands exit 1 and
change nothing. Without a service, `run` executes standalone only when no
target reservation or unfinished campaign is pending; otherwise it names the
holder and refuses. `runs stop` always needs the service.

Agents start long runs detached (OSC-495): `run <scenario> --target <id>
--pipeline-mode <mode> --detach --client-request-id <id> --output json` starts
the run in the service and prints `{"id":...,"status":...}`. Retrying with the
same client request ID returns the existing run instead of starting a second
one (the service keeps these IDs in memory, so not across a service restart).
`runs watch <run-id> --output json` prints one JSON line per status change,
reconnects after a dropped connection for up to 10 minutes, and exits 0 PASS,
1 FAIL, 2 INCONCLUSIVE or SKIPPED, 3 ERROR, INTERRUPTED or watch failure, 4
cleanup DIRTY or UNKNOWN (takes precedence). `runs show <run-id> --output json`
reads the full result. A detached run is an ordinary service run, so the UI
lists it with the same progress as one started there.

Every campaign and correlation run holds a target reservation from admission
until its cleanup is verified `CLEAN` (or `NOT_REQUIRED`). A campaign holds its
target alone; correlation runs share a target with each other but not with a
campaign. A `DIRTY` or `UNKNOWN` run keeps its reservation until
`cleanup retry` (or `campaign cleanup`) verifies it. A run that fails before
touching the target (its plan does not compile or its OSCAR client cannot be
built) ends `INTERRUPTED` with cleanup `NOT_REQUIRED` and frees its
reservation. A `QUEUED` row left by a crash is marked `INTERRUPTED` at the next
start and released the same way. The transaction that records verified
cleanup also deletes the reservation, so a finished `CLEAN` campaign or
precheck leaves no row in `target_reservations`.

`target add --disposable` marks an OSCAR that CorrTest may change globally
and reset, such as `oscar-test.home.arpa`; without it a target is not
disposable. The ledger also knows a third reservation kind, `shared`, for
step-only campaigns that declare only owned effects: they share a target with
each other, never with a lane campaign.

Admission classifies the whole execution path before writing anything:
prechecks read only; lane preparation (notifier isolation) takes the target
alone but is admitted on any target, because teardown restores it from the
journal; a step marked `effect: global`, or an `api-call` step with no
`effect`, takes the target alone and is refused with
`target_not_disposable` unless the target is disposable; recovery restores
journaled mutations whatever the flag says. A step-only campaign whose steps
are all `owned` runs beside others on the same target, with its own name
prefix (`ct-<id>-`) and label (`corrtest_run=<campaign id>`), recorded in its
options event. Each campaign stores the target it was admitted on; recovery
and `campaign cleanup` refuse to touch a campaign from a service now
configured for another target, and its reservation stays held.

Step-only campaigns (a `CampaignScenario` with `setup`, `checks` and
`teardown` but no `lanes`) run in the step executor: setup in order, then
checks (`when: during` at `at` after start, `when: after` by default), then
every teardown step, even after a failure or a stop. They need no beast01
worker, notification sink, SNOW credential or probe key; if those files are
missing the service still starts and refuses only lane campaigns. Step types
are `create-rule`, `create-policy`, `send-alert`, `wait-until`,
`check-alert`, `check-ticket` (Elastic cases on the target's ticket backend),
`check-notification`, `cleanup` and `api-call`. An `api-call` must declare
`effect` and a `cleanup` request; a global one also declares `prior`, the
read whose answer is saved before the change and put back at teardown with
read-back evidence; a `credentialProducing` call must list `secretOutputs`.
A check's `between: {from, to, max}` fails when the gap between two events
recorded by earlier steps (`<step>.sent`, `.seen`, `.opened`, `.comment`)
exceeds `max`. Every mutation is journaled before it is sent; a create whose
answer was lost is never repeated, and teardown finds it by its owned name.
Cleanup reports `CLEAN` only when verified, else `DIRTY` or `UNKNOWN`. Step
evidence is sanitized before it is stored: secret keys, declared secret
outputs, stored credential values (raw, URL-encoded, base64), URL queries and
error text are redacted before the 64 KiB cap, unparseable bodies keep only
size and type, and a run stores at most 64 MiB of bodies. Headers are never
captured. `campaign start --scenario resend-policy@v1` runs the shipped
resend-policy test (global effect: disposable targets only).

A scenario with both `lanes` and steps runs the lane prechecks first, then
setup before any traffic, `when: during` checks at `at` after the lanes
start, and the `after` checks and teardown once the lanes drain, before lane
cleanup. A failed step fails the run; a failed setup step sends no traffic.
It needs every lane collaborator as well.

To clear a reservation that looks stale, never delete the row by hand. First
check its owner (`runs show <id>` or `campaign status <id>`). If the owner is
unfinished or its cleanup is `DIRTY` or `UNKNOWN`, the target may still carry
its rules, alerts or settings: run `cleanup retry <run>` or
`campaign cleanup <campaign>`, and the reservation is released when cleanup
verifies `CLEAN`. A row whose owner already shows `CLEAN` or `NOT_REQUIRED`
(left by a release before OSC-507) is released at the next admission on that
target.

After a restart the service recovers unfinished campaigns. A campaign whose
records show the worker lane may have been dispatched is torn down only after
the beast01 worker fences the lane: it stops the lane, waits for it to finish
and refuses any later Start for it in that worker boot. Every Start carries the
worker boot identity recorded before dispatch, so a Start delayed across a
worker restart is refused. Until the worker confirms, the campaign stays
unfinished with cleanup `UNKNOWN`, keeps its reservation and recovery retries
every minute. The ledger records the `UNKNOWN` transition once, not every retry.
While recovery is pending it holds the campaign gate: browser, API and CLI
runs on any target are refused with "a campaign is active", and
`campaign cleanup` cannot run. There is no override. To clear it, make the
beast01 worker reachable on the address the controller uses and running the
same CorrTest version; the next retry fences the lane and releases the gate.
`journalctl` shows `campaign recovery unconfirmed` with the reason on each retry. Records from before OSC-493 carry no boot identity and are never
confirmed automatically. The controller and the worker must run the same
CorrTest version: a newer worker refuses Starts without a boot identity, and an
older worker has no fence route.

Browser runs can be cancelled from their run-detail page. The process detaches a bounded cleanup context from the cancelled operation, persists terminal cleanup evidence, and waits for active cleanup before closing SQLite during shutdown.

Preview retention before applying it:

```bash
oscar-corrtest retention preview --before 2026-08-01T00:00:00Z
oscar-corrtest retention apply --before 2026-08-01T00:00:00Z --yes
```

Only terminal `CLEAN` or `NOT_REQUIRED` runs qualify. Each artifact is hash-verified again immediately before deletion; dirty, unknown, active, pending-artifact, missing, or changed runs remain preserved. Each invocation is capped at 500 candidates.

The Scenarios UI accepts bounded strict YAML/JSON source. Preview compiles through the same compiler without contacting OSCAR; import persists the original validated source by its SHA-256 digest.

Use the catalog to preview any built-in, compare P01 with N01, and select
**Clone as custom** before editing. The compiled pane exposes alertname,
`category=corrtest_<pattern>`, `oscar_test_run_id`, rule criteria, assertion
values, and manual OSCAR filters. See [scenario-authoring.md](scenario-authoring.md).

## Scenario authoring and live lifecycle

Use `/authoring` for the target-free Authoring guide. Its Quickstart, Schema,
Patterns, Assertions, and Validation sections provide 16 basic/advanced
examples, each with YAML, compiled-contract, OSCAR API JSON, and lifecycle
views. Opening an example in Scenarios creates an unsaved editable draft;
**Save custom scenario** is the explicit persistence action.

The preview does not contact OSCAR or prove live target compatibility. A live
run first validates a real rule payload and reserved-label survival, then
creates exactly two temporary correlation rules for P01 and N01. It does not
create ordinary OSCAR alert rules. Source stimuli use `POST /api/v1/alerts`;
CorrTest resolves server identities from authoritative history, records
evidence, resolves its injected alerts, and deletes only returned rule IDs.
Phase A is audit-only. Use Phase B when a synthetic parent or notifier outcome
is part of the required evidence. The full authoring workflow, field reference,
and generated schema drift command are in [scenario-authoring.md](scenario-authoring.md).

## Operations and application logs

The Operations page manages the write-only global API key, shows the effective
configuration/state/log paths, exposes current-user service state, and follows
redacted structured records. The primary file is `application.jsonl`; rotation
keeps five 10 MiB backups. Downloads are limited to the displayed application
and bootstrap sources. Operational logs help diagnose the harness but are not
correlation verdict evidence.

Linux/macOS defaults include `$HOME/.config/oscar-corrtest/.env`; Windows uses
`%LOCALAPPDATA%\oscar-corrtest\.env`. Use `oscar-corrtest service install`,
`service start`, `service stop`, `service restart`, `service status`,
`service logs`, and `service uninstall` for the equivalent lifecycle CLI.

## Serving modes

The default starts an unauthenticated HTTP listener on every interface:

```bash
oscar-corrtest serve
```

Open `http://<server-ip>:8787`. No OSCAR API key, UI token, certificate, proxy,
or tunnel is needed to start or browse the UI. Because any reachable peer can
view evidence and initiate mutations through configured targets, constrain
port 8787 with the lab network/firewall boundary.

Loopback mode remains available for local-only access and applies the strict
loopback Host allowlist:

```bash
oscar-corrtest serve --listen 127.0.0.1:8787
```

HTTPS without authentication (the UI has no login or token):

```bash
oscar-corrtest serve --listen 0.0.0.0:8787 \
  --tls-cert /etc/oscar-corrtest/tls.crt --tls-key /etc/oscar-corrtest/tls.key
```

Without auth on a non-loopback address, requests must use an IP address or a
name listed with the repeatable `--allowed-host <name>` flag in the `Host`
header; anything else gets `421 Misdirected Request`. This blocks DNS-rebinding
pages. List every name operators or a reverse proxy use, for example
`--allowed-host corrtest.example.internal`.

Bearer mode is for machine-only endpoints such as a campaign worker. It requires
TLS and an `Authorization: Bearer` header on every request; browsers cannot sign in.
`--campaign-worker` refuses to start without it:

```bash
oscar-corrtest serve --listen 0.0.0.0:8787 --campaign-worker --remote-mode bearer \
  --auth-token-file /run/credentials/corrtest-worker-token \
  --tls-cert /etc/oscar-corrtest/tls.crt --tls-key /etc/oscar-corrtest/tls.key
```

Behind an authenticated reverse proxy, restrict accepted peers and require the exact identity header/value the proxy overwrites:

```bash
oscar-corrtest serve --listen 0.0.0.0:8787 --remote-mode trusted-proxy \
  --proxy-header X-Forwarded-User --proxy-value corrtest-operators \
  --trusted-proxy 10.20.0.0/16
```

Never expose trusted-proxy mode directly to untrusted networks. Firewall the listener so only the declared proxy networks can connect.

The scratch container defaults to `help`, so it never starts a network service
implicitly. Its `/var/lib/oscar-corrtest` directory is owned by UID/GID 65532.
For the directly reachable default:

```bash
docker run --rm -p 8787:8787 -v corrtest-data:/var/lib/oscar-corrtest \
  oscar-corrtest serve --data-dir /var/lib/oscar-corrtest
```

The same firewall warning applies. Use restricted trusted-proxy mode when the UI
needs an authentication boundary. Do not publish a
loopback-bound container port and assume it is reachable through Docker's port
forwarding.

## systemd credentials

The included example unit listens on `0.0.0.0:8787`, matching the application
default. It is not installed by either user-scoped installer. For a bearer-mode
campaign worker, provision a credential without placing its value in the unit or
environment:

```bash
systemd-creds encrypt --name=corrtest-worker-token - /etc/credstore.encrypted/corrtest-worker-token
```

Add `LoadCredentialEncrypted=corrtest-worker-token` and `--auth-token-systemd corrtest-worker-token` to a local unit override, together with TLS certificate/key paths. OSCAR target credentials use the same `systemd` reference model.
