# Aged open-row fan-in fixture

This operator-only helper adds exactly 55,000 synthetic, one-day-old ordinary write receipts to each of the 1–16 OPEN History rows pinned by an aged fan-in run. It never creates resolved predecessors, changes History counters, changes policy, or grants CorrTest database write access. The receipt count is synthetic age/depth evidence; measured real write throughput excludes these receipts. The separate repeated-alert scenario covers aged resolved predecessors.

The release includes `scripts/seed_fanin_receipts.py`; it needs Python 3.10+ and a MySQL client on a trusted POSIX operator machine (Linux or macOS). Windows archives include the helper for use from such an operator host. It has no dependency on another branch or private checkout. Use only an isolated test database with an explicitly verified writer fence. Keep the database running: a changed database identity or boot invalidates this run.

## Fixed hold and evidence

Generate the closed fan-in plan with `--age-hot-receipts` and run with the private `--fixture-completion` path. After prime and four-variant calibration, CorrTest emits `fixture-manifest.json` at plan start +30 seconds. The operator has a fixed 900-second hold. Completion is due at +915, leaving 15 seconds for CorrTest's independent read-only validation before measurement at +930. There is no extension or catch-up traffic. A late fixture is incomplete qualification, not a performance result.

All input files must be regular, owned by the operator, mode 0600, and at most 1 MiB. Use a private directory. Preserve the exact compact `ledger/plan.json` and runner manifest bytes; their hashes bind every proof. Do not reformat or manually rewrite them. Every output is exclusive: choose a new seed-proof filename for an idempotence rerun; never overwrite prior evidence.

Three stages are required:

1. While services are still running, capture the environment and create the baseline.
2. Stop all application writers and inspect remaining database clients and enabled database events. Apply the deterministic seed while that fence is held. The flags attest to an independently established fence; the helper does not stop containers or prove that a transiently empty transaction list is a fence.
3. Restart writers, restore the exact scoped native route, verify successful reload and application readiness, then capture the environment again and run read-only completion. The SQL query must start after the recorded readiness time and finish within the final 60 seconds before the +915 deadline. A seed proof alone cannot resume measurement.

## Environment capture

The operator produces a private JSON object with exactly `target`, `capturedAt` (UTC), `bootstrap`, and `runtimes`. Capture it after the runner manifest exists and admit it to the helper within 30 seconds. For completion, capture after `resumeVerifiedAt`.

`bootstrap` is the complete response from the normal authenticated, TLS-verified `GET /ext/mw/api/v1/fingerprint-policies/bootstrap`. Keep credentials in the existing private operator credential mechanism, never in command arguments or evidence. This endpoint inventories actual baseline inputs; it does not alone prove the loaded serving mode. The helper rejects blockers/drift and requires alertmanager, correlator and taskmanager reports. Alertmanager/correlator envelopes must match their reports; taskmanager may have a null envelope. The helper validates shape and binding, not the service MAC itself: authentication is the endpoint/operator capture boundary.

`runtimes` has one record for each of `alertmanager`, `webhookreceiver`, `correlator`, `taskmanager`, `native-alertmanager`, with exactly:

```json
{"service":"alertmanager","imageId":"sha256:<64 lowercase hex>","configDigest":"<64 lowercase hex>","policyMode":"compatibility"}
```

Collect the actual running image IDs with selected read-only Docker inspection. Compute each configDigest from the same canonical, selected nonsecret fingerprint/route configuration before and after restart; retain that selected input alongside the capture. Verify effective `FINGERPRINT_POLICY_MODE=compatibility` in the installed service, resolving an absent setting against its installed default rather than guessing. Native Alertmanager uses `policyMode: "not-applicable"`. Do not retain full environment dumps, credentials, arbitrary Docker inspection, or packet bodies. The capture is explicitly trusted operator evidence; the helper does not remotely authenticate Docker observations.

The helper verifies the original publication digest, exact agreement between published and bootstrap service reports, and full signed-report binding. The baseline then compares the entire publication, including unknown semantic fields, plus service inputs/provenance and running image/config/mode records. Only the publication digest and nonce/MAC fields in the direct compatibility service-report observation envelopes are excluded from this comparison: fresh authenticated observations change these transport attestations without changing policy. Original captures and their capture hashes remain unchanged. Keys named nonce or mac elsewhere remain compared. Existing baselines made with the older raw-digest comparison must not be rewritten or reused for a fresh run. The actual first measured callback decision is still checked by CorrTest before its next burst; this environmental comparison cannot replace that check.

## Commands

Set the following paths/identities using the actual runner files and independently inspected isolated database. `DB_HOST` means MySQL `@@hostname`, and `DB_ID` means `@@server_uuid`, not the connection address. The private MySQL defaults file supplies only the operator's normal client connection credentials.

```sh
python3 scripts/seed_fanin_receipts.py baseline \
  --plan "$PLAN" --manifest "$MANIFEST" --environment "$BEFORE_ENV" --out "$BASELINE"

python3 scripts/seed_fanin_receipts.py apply \
  --plan "$PLAN" --manifest "$MANIFEST" --baseline "$BASELINE" --out "$SEED_PROOF" \
  --defaults-extra-file "$MYSQL_DEFAULTS" --database oscar \
  --expected-db-host "$DB_HOST" --expected-db-server-id "$DB_ID" \
  --confirm-isolated-target "$TARGET" --writers-stopped

# After independently verifying resumed writers, route reload and readiness:
python3 scripts/seed_fanin_receipts.py complete \
  --plan "$PLAN" --manifest "$MANIFEST" --baseline "$BASELINE" --seed-proof "$SEED_PROOF" \
  --environment "$AFTER_ENV" --out "$COMPLETION" \
  --defaults-extra-file "$MYSQL_DEFAULTS" --database oscar \
  --expected-db-host "$DB_HOST" --expected-db-server-id "$DB_ID" \
  --confirm-isolated-target "$TARGET" --writers-running --route-ready \
  --resume-verified-at "$RESUME_UTC"
```

`--mysql` may select an operator-installed client binary; it is executed without a shell. MySQL errors are sanitized rather than copying connection diagnostics to evidence. Each operation has a 120-second upper bound, reduced to the remaining hold time, and a five-second row-lock timeout. Partial seed failures are rerunnable within the hold with identical IDs and timestamps. No automatic cleanup deletes receipts or History.

Completion includes exact per-row fixture and total ordinary counts, oldest/newest synthetic times, fresh query timing/database identity, and the baseline/seed file hashes. Its depth source is explicitly `OPERATOR_VERIFIED_DEPTH`. CorrTest independently verifies pins, boot and source evidence, consumes completion once and records it durably; it does not claim a second independent SQL depth query. Retain all baseline/capture/seed/completion artifacts. Missing, stale, changed, partial or late evidence must remain inconclusive; never manually manufacture a completion file to advance the run.

After the measured run, perform the normal exact-owned History/native cleanup and read-only recollection. Process exit, source expiry and successful fixture completion do not independently prove semantic cleanup.
