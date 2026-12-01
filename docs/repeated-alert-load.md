# Repeated-alert receipt contention (OSC-409)

Use **Run test → Run an SNMP load test → Repeated hot alerts** on an isolated qualification installation. Select 1, 10 or 100 hot alerts, an installed trap family, a rate of 1–25 local sends/second and a duration of 60–21,600 seconds. The offer must contain at least ten packets per hot key. Ten separate unaged controls receive 10% of offers; the hot pool receives 90%. Defaults in the existing form remain the ordinary mixed-lifecycle workload. Its original 600-second limit is unchanged.

This exercises stable mapped SNMP identities with many accumulated ordinary receipts. It is not proof of every receipt or full release qualification. See coverage below before interpreting PASS.

## Preparation and operator fixture

1. Verify the isolated target and isolate real notification/ticket destinations. Record source revisions, image digests, mapping versions, notifier settings and run ID. Start with ticketing off. Run a small ordinary SNMP smoke first; every selected family must also pass this run's existing problem/repeat/clear preflight.
2. Start the repeated workload. CorrTest primes the exact hot and control identities, waits for firing History, then pauses in `SETTING_UP`. Refresh the run page. Save the displayed **Prepare aged receipts** manifest as `fixture.json`. The same JSON is retained in the `trap.fixture-ready` timeline event and exported evidence bundle.
3. Stop affected target writers and wait for in-flight transactions to finish. Keep MySQL running. Do not stop the CorrTest process. The preparation barrier expires after one hour. If the target automatically resolves/replaces these episodes while writers stop/recover, the run will refuse to test their unaged successors.
4. On the operator machine with Python 3 and the MySQL client, prepare an owner-only MySQL defaults file pointing at the isolated target. Keep credentials outside the checkout; do not paste them into the UI or command arguments. Independently obtain the database's exact `SELECT @@hostname` value. The value may be a container hostname, not the OSCAR hostname.
5. Validate, then seed using the packaged helper:

   ```sh
   python3 scripts/hot_receipt_fixture.py fixture.json \
     --defaults-extra-file /private/path/qualification-mysql.cnf \
     --expected-db-host VERIFIED_MYSQL_HOSTNAME \
     --confirm-isolated-target TARGET_FROM_MANIFEST --writers-stopped

   python3 scripts/hot_receipt_fixture.py fixture.json \
     --defaults-extra-file /private/path/qualification-mysql.cnf \
     --expected-db-host VERIFIED_MYSQL_HOSTNAME \
     --confirm-isolated-target TARGET_FROM_MANIFEST --writers-stopped \
     --apply > fixture-evidence.json
   ```

   Default: 55,000 synthetic ordinary receipts per hot row, another 55,000 on a synthetic resolved predecessor with the same fingerprint, plus 2,000,000 NULL-history background receipts. `--background 0` supports a smaller smoke fixture; use the default for the aged-global-database comparison. `--per-history` permits 55,000–100,000 and `--background` permits 0–5,000,000. Each insert batch contains at most 1,000 rows. Synthetic receipts use deterministic UUID delivery IDs and a fixture-specific digest; reruns resume without duplicating those IDs. They do not increment History occurrence counts or claim to represent accepted alert deliveries. Existing History rows, schema, receipts and controls are not modified or deleted. One deterministic synthetic resolved History row is inserted per hot key, dated one day before the real firing and marked `resolution_source=corrtest_fixture`. It has no source labels or external effects. This puts aged closed history behind the incident’s latest-resolved lookup without suppressing newer firings. The helper requires trap_clear/manual mode.

   The helper uses OSCAR’s `utf8mb4_unicode_ci` collation for converted SQL literals, including on MySQL clients that default to `utf8mb4_0900_ai_ci`. The helper checks exact ID, fingerprint, alert name/key, firing state and ordinary ownership before and after seeding. It checks live managed links, archived managed receipts and the OSC-408 ownership marker when available. Explicit target and writer confirmations are operator attestations, not automatic host isolation or writer fencing. Keep writers stopped until the helper exits. A failed/interrupted seed may leave a partial fixture; retain the manifest and rerun it. Do not resume using partial output.
6. Resume target writers and wait for readiness. Configure and record a native route restricted to this run, with short group/repeat intervals, then start the read-only sampler described below. Keep it running through the hold. A fresh sample is required before resume. Paste the completed JSON into **Fixture script JSON output**, confirm writers are running, and select **Resume repeated-alert traffic**. Wrong-run, wrong-target, missing/extra/duplicate History IDs and receipt counts below 55,000 are refused. Resume is single-use. The service records operator evidence but has no database credentials and does not independently verify the SQL counts.
7. CorrTest re-reads every primed hot/control History row before offering traffic. A changed History ID, fingerprint, native `am_fingerprint`, or firing state prevents the offer. This avoids passing against newly created, unaged rows after restart.

## Offer, observations and cleanup

The entire hold reuses the same compiled varbinds and keys. Send sequence/timing stays in CorrTest's ledger; it is not added to native identity labels. Both hot and control pools receive repeated firings. Each packet consumes the existing global rate budget; no catch-up bursts or concurrent subprocess sends are introduced. The test creates downstream concurrency through the target's normal workers. It does not claim a simultaneous client burst.

A separate observer samples exact owned History approximately every ten seconds with a ten-second read budget. It records observed occurrence counts, History IDs, native fingerprints and API read duration. These are observation samples, not per-event end-to-end latency or transaction timing. Missing/drifting/resolved rows or failed observation stop new traffic. Occurrence counts are informational: repeated deliveries of the same native fingerprint/startsAt deliberately do not increase them. Operator receipt telemetry supplies the write-progress check instead. Missing or stale receipt telemetry stops traffic.

At the end, the normal paced clear/drain path runs. PASS requires the complete offer, exact stable owned resolved lifecycles, at least two progress samples, native identity evidence, and completed ordinary receipt progress on every hot/control row in every complete 120-second observation window. Windows begin at the first sample whose collection interval starts after the hold starts, with a five-second margin for allowed clock lead; pre-hold increments cannot count. Each window compares samples whose collection intervals stay inside that window. Missing evidence stays INCONCLUSIVE; mapping/duplicate failures remain FAIL. Synthetic receipts and tail/cleanup deliveries cannot satisfy receipt-progress checks. Use at least 180 seconds for qualification; shorter holds may contain no complete window and remain INCONCLUSIVE. UDP local success is not receiver acknowledgement, so counts are not required to equal offered packet counts.

Cancellation at the preparation barrier also enters scoped cleanup. Resume the target writers before cancellation if possible; otherwise clear attempts can remain ambiguous and cleanup stays UNKNOWN/DIRTY. A crash or persistence failure retains interrupted cleanup responsibility and is not automatically resumed. The preparation timeout does not authorize dropping seeded data. Reset the disposable installation using its normal lab procedure after exporting evidence; this helper has no delete mode.

## Read-only receipt telemetry

Native Alertmanager's default repeat interval can suppress unchanged alerts for hours. Repeated SNMP sends alone do not prove repeated database writes. Before the hold, use an operator-managed route matching only the exact run's `alert_key` tokens; retain its original configuration and restore it after cleanup. Record the effective receiver, grouping, group interval and repeat interval. For example, a five-second group/repeat interval exercises repeated callbacks while retaining stable native identities. Validate the route against the installed native version and prove new real receipts in a smoke before the long run. Do not shorten the global default route.

The manifest includes ten control rows as well as hot rows. With writers running, inspect the collector plan:

```sh
python3 scripts/hot_receipt_sampler.py fixture.json \
  --defaults-extra-file /private/path/qualification-mysql.cnf \
  --expected-db-host VERIFIED_MYSQL_HOSTNAME \
  --confirm-isolated-target TARGET_FROM_MANIFEST --explain
```

The collector uses the existing `created_at` index and a fixed recent lower bound, so it does not repeatedly count the aged receipt population. It excludes fixture digests and counts only completed ordinary receipts. Missing/nonfiring History rows are errors, not zero counts. Query timeout is ten seconds. Keep the query plan and collection duration as evidence.

Start collection and submission before selecting Resume. Both helpers run under operator control; the CorrTest service receives no MySQL credential. When the database client and controller connection are on the same operator machine:

```sh
set -o pipefail
python3 scripts/hot_receipt_sampler.py fixture.json \
  --defaults-extra-file /private/path/qualification-mysql.cnf \
  --expected-db-host VERIFIED_MYSQL_HOSTNAME \
  --confirm-isolated-target TARGET_FROM_MANIFEST \
  | tee receipt-samples.jsonl \
  | python3 scripts/submit_receipt_samples.py \
      --controller-url http://127.0.0.1:8788 --run-id RUN_ID
```

For separate hosts, run the sampler through the operator's SSH connection and forward its stdout through this same submission helper. Connect to the controller through a loopback SSH tunnel. Preserve stderr and enable pipeline failure reporting. The submitter obtains the existing run CSRF token and posts bounded forms to `/runs/RUN_ID/receipt-sample`; it stops on rejected evidence. End-of-hold rejection is expected after the runner closes its receipt feed, before sending clears.

Samples arrive every ten seconds. The runner requires the exact run/target/hot/control population, increasing sequence and capture times, unchanged collection lower bound/database identity, stable estimated database boot time, nondecreasing counters and at most a 30-second gap. A collector restart cannot silently reset this sequence. The first in-hold sample anchors measurement; earlier increments are discarded. Every complete 120-second window must advance every row. One late burst cannot satisfy multiple windows.

The report includes raw accepted samples, measured receipt throughput and the receipt hold end time. One receipt per row per window proves limited sustained progress, not production throughput or simultaneous same-row contention. Compare the measured rate with the intended profile and retain independent lock/transaction evidence. The 90/10 SNMP offer split need not produce the same receipt split because native grouping/repeat schedules also control callbacks.

## Before/after database and pipeline evidence

Run identical profiles on independently prepared old and fixed builds. Pin all build/config values; use the same rates, population sizes and durations. Start near 250 traps/minute (4/s = 240/minute; 5/s = 300/minute), then increase to a bounded 25/s stress run. The fixed-pool 90/10 split is a concentrated stress profile, not an exact replay of AT&T's distribution or each key's five-writes/minute cadence.

The helper can take read-only DB counter snapshots while writers run:

```sh
python3 scripts/hot_receipt_fixture.py fixture.json \
  --defaults-extra-file /private/path/qualification-mysql.cnf \
  --expected-db-host VERIFIED_MYSQL_HOSTNAME \
  --confirm-isolated-target TARGET_FROM_MANIFEST --snapshot > before.json
```

Capture again after drain as `after.json`. Compare available `Innodb_deadlocks`, `Innodb_row_lock_waits`, `Innodb_row_lock_time`, current waits and `Uptime`. Missing counters are unknown; a DB restart/reset invalidates simple deltas. Snapshots are cumulative DB-wide counters, not attribution to this run. Do not use snapshots alone to claim lock duration or deadlock causality.

Collect bounded target-side statement/transaction durations, rows examined, lock-wait edges, queue age/depth, trap drops, CPU, memory and authenticated UI latency throughout the hold. Retain failed or incomplete samples. An empty queue or fast HTTP request is not durable delivery proof.

## Coverage still requiring separate qualification

This scenario covers one continuously open episode per identity followed by a clear. It does **not** yet cover real same-identity clear/refire races or exact downstream delivery-ID replay. The synthetic predecessor exercises the latest-resolved candidate lookup; verify actual target statement/lock evidence to establish which queries ran. Sending the same SNMP trap again creates another source input; it is not an idempotency-key replay.

Full OSC-409 qualification remains open until those lanes, durable accepted-delivery reconciliation, restart under traffic, ticket-enabled testing and a multi-hour old/new soak have evidence. Source/backend OSC-408 has a separate focused MySQL gap-lock regression. Neither that regression nor a CorrTest PASS here proves production capacity. No remote campaign, target restart or production operation is performed by installing this code.
