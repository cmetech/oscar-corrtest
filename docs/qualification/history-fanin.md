# Repeated writes to shared History rows

`history-qualify fanin-plan` creates a closed native-ingress workload for OSC-419. Four ordinary firing severity variants (major, minor, warning and critical) must have distinct native fingerprints while converging on the same OSCAR fingerprint and exact open History row for each hot key. The run refuses to continue if the effective compatibility fingerprint policy includes severity, changes, or cannot be proved. It does not change that policy.

This is a separate workload from the lifecycle baseline/patch comparison with an optional operator-run aged-receipt hold. Running it only after the patch provides patched-build qualification, not a before/after comparison. It uses the ordinary webhook profile and read-only observer credentials described in [History lifecycle qualification](history-lifecycle.md). No database writer credentials are added to CorrTest.

## Prepare and run

Use an isolated target and one campaign at a time. Install a run-scoped native route matching the exact `oscar_test_run_id`, grouped by `alertname` and `severity`, with group wait 1 second, group interval 5 seconds, repeat interval 10 seconds and resolved notifications enabled. Copy the effective ordinary receiver. Record effective configuration and successful reload. Preserve the original configuration and restore it only after verifying the current bytes still match this campaign's owned version. Never replace the global default route for the test.

```sh
oscar-corrtest history-qualify fanin-plan --run-id fanin_001 --target oscar01 \
  --hot-keys 16 --repeats 32 --output fanin-plan.json
oscar-corrtest history-qualify run --plan fanin-plan.json --directory evidence-fanin_001 \
  --webhook-url https://oscar01.example/webhookreceiver/webhook/corrtest_ordinary_v1 \
  --api-key-env CORRTEST_WEBHOOK_KEY --ca-file ./oscar-ca.pem \
  --mysql-defaults-file ./observer.cnf --expected-db-host DATABASE_HOSTNAME \
  --confirm-isolated-target oscar01 --external-cleanup
```

Start defaults to 30 seconds after plan generation; prepare the route first, or set a future `--start` within five minutes. No resume, replay, arbitrary label or timing override is supported. The defaults (one key, three measured rounds) are a short functional check and cannot establish sustained throughput. Bounds are 1–16 hot keys and 1–32 measured rounds, fixed 15-second rounds and 10-second validity. Eight HTTP requests may be in flight at once; offered requests must remain within the planned two-second burst window.

The first round primes one major variant per key. The second calibrates all four variants against those rows. Subsequent measured rounds must first prove that every predecessor native episode reached its terminal callback. Trap-clear problem mode keeps the shared History rows open across native expiry. Each round uses fresh startsAt values; variant and round IDs stay in the external plan, never in identity-changing payload labels. A missing terminal, split History, unknown source, late schedule or changed database boot stops future offers. Accepted and uncertain sources remain cleanup responsibilities.

Scheduled observations are serial and start no sooner than two seconds after the previous observation started; collection and evidence-recording time count toward that interval. Slow queries do not cause concurrent or catch-up polls. A scheduled query is not started at the fixed proof boundary. The runner still requires actual completed-receipt observation before the next round, not merely an earlier admission timestamp; a slow collection can therefore still stop the run. Explicit post-burst and fixture-readiness observations remain in place.

For ordinary pre-burst waits, the runner checks predecessor proof as observations arrive. Once the existing proof succeeds, it retains that snapshot and waits without further polling until the original burst time. This avoids a redundant collection delaying an already-proved burst. Readiness applies to one round only; it does not change offer times, the two-second send cutoff, receipt observation timestamps or proof deadlines. Mutable History state or policy may change after the ready snapshot, so one scheduled burst can occur before the next post-burst observation rejects further offers or final qualification. This is an explicit observation gap, not a guarantee that state cannot change. The aged fixture hold and completion-validation protocol continue collecting as before.

At the largest profile there are 2,128 sources. The last burst starts at +495 seconds, its native validity ends at +505, the fixed measurement ends at +510, and default final observation ends at +540. The measured interval is +30 through +510: four complete 120-second windows. Sixteen keys produce a nominal 4.27 fresh firing offers/s; only actual completed History writes establish the observed rate. Native terminal guarded receipts add separate load and are never counted as History updates.

## Read the evidence

The report separates functional fan-in, fixed-window fresh firing writes and per-History rates, guarded receipts, late admissions, pending same-row work, cleanup and overall capacity. The primary firing count admits one completion per expected native pair. Additional completed firing receipts for the same pair appear separately as `repeatedPairFiringReceipts` and their own rate; receipt/callback replay does not increase either count. Their sum describes observed completed writing receipts without inflating fresh-source delivery. A source belongs to the window of its planned native start and must be admitted inside that window; late writes are reported separately and never moved into a later window to hide the miss. Priming, calibration, synthetic receipts and cleanup are excluded. A trailing partial window cannot establish sustained throughput. Sustained PASS requires at least one complete 120-second window and every expected per-row firing write in each complete window; the full profile supplies four windows.

Pending same-row work means distinct, proved callbacks for one row were received before another admission completed. It does not prove simultaneous database transactions or lock waits. The report leaves database transaction overlap UNKNOWN; use the external read-only lock/transaction sampler for direct evidence. Fast corrected writes may finish between samples. Global wait counters include unrelated traffic. Functional or sustained-delivery PASS does not itself certify system capacity: retain queue/drop, CPU, authenticated UI latency and database measurements separately. Native-ingress offered rates are not SNMP trap throughput.

Each receipt retains the exact callback/member/native identity proof and actual source-command fingerprint decision. The ledger stores delta observations to avoid repeatedly copying growing receipt evidence; it retains original source responsibility and completion observation times. Collection, plan and ledger limits remain enforced. The maximum-profile budget test includes realistic bound and guarded proofs plus cleanup/recollection reserve; reaching a limit remains inconclusive, never truncated success.

## Cleanup and export

After the final native terminal observations, clear every exact owned History ID through the normal OSCAR History action. Include any unexpected additional row reported during a failed run. Do not delete rows. Then use the same read-only `observe` and `report` commands documented for the lifecycle lane. CLEAN requires every offered severity variant's own firing/terminal native proof and resolved History; one variant cannot discharge another. Cancellation stops scheduling and retains unknown network outcomes. Missing or deleted evidence remains UNKNOWN.

Restore the campaign-owned native route with verified readback/reload and stop owned external samplers. Keep the evidence ZIP, exact source/image identities, effective policy/route and external observations. The optional aged mode uses the specialized operator helper and verified writer fence; the runner never receives database write credentials or performs retention.

## Combine fan-in with aged receipts

Add `--age-hot-receipts` when generating the plan and `--fixture-completion /private/completion.json` when running it. Follow [the operator fixture procedure](history-fanin-fixture.md). After successful calibration, the runner writes a private `fixture-manifest.json` and records `fixture-hold`. The operator binds a pre-fence environment baseline to that exact manifest, stops and verifies writers, seeds 55,000 historical receipts on each pinned **open** row, resumes writers, and publishes fresh read-only depth and environment proof. No resolved predecessor or background rows are seeded in this mode; the OSC-409 companion covers that separate guard path.

The hold is fixed at 900 seconds. Completion must be published by +915; the independent pin/source/database check must finish before the first measured burst at +930. The maximum profile ends its last offer at +1395, native validity at +1405, measurement at +1410, and default settling at +1440. There is no catch-up, deadline extension or partial-depth pass. Missing, stale, foreign, reused or late completion stops the run before measured offers. Cancellation retains cleanup responsibility for accepted calibration sources.

The report labels depth `OPERATOR_VERIFIED_DEPTH` and environmental continuity `OPERATOR_VERIFIED_ENVIRONMENT`: these are fresh operator SQL/inventory attestations bound through the manifest, baseline and seed proof, not a claim that the runner independently counted synthetic receipts or inspected Docker. The runner independently rechecks native source proof, exact open rows, policy decisions and database boot. Every subsequent measured round still requires actual callback policy agreement. Whole-run database counters include fixture maintenance; use phase-labeled external samples for load-only comparisons. Synthetic receipts are older than the collection window and never contribute to delivery, terminal, or firing-write evidence.
