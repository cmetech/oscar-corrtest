# Ordinary History lifecycle qualification

`history-qualify` is an operator-run lane for OSC-416 and OSC-417. It sends a finite synthetic schedule through `corrtest_ordinary_v1`, reads bounded SQL evidence with an operator-owned SELECT account, and exports the normal CorrTest evidence ZIP. It does not change the service database credentials, generic scenarios or housekeeping configuration.

Use an isolated OSCAR installation with the pinned ordinary webhook profile installed. Verify the effective profile hash before traffic: some Mapping API versions lowercase descriptions and therefore change this existing fixture hash. Such installations require an explicitly scoped operator fixture correction to preserve the published artifact; never relax `If-Match` or substitute a different profile hash. Confirm its identity and database hostname independently. Use a fresh run ID and retain every evidence directory, including interrupted runs. Do not use this lane against production.

The schedule covers fresh repeated clears with strictly separated native intervals, delayed different-fingerprint problems, genuine re-fires, older/equal/missing device clocks, reboot segments, ordinary guarded trap/manual timeout resolutions, and receipt/stale echo guards. Native grouping or timing can prevent a requested echo branch from occurring: that result is INCONCLUSIVE, never evidence that the branch passed. A bounded smoke gate requires actual first delivery and terminal native lifecycle evidence before further offers.

## Operator setup

Install the MySQL command-line client. Create a private mode-0600 MySQL defaults file with the connection settings of a SELECT-only account. The observer reads `oscar` History/labels/delivery pairs/write receipts, native callback receipts/batches, database identity and uptime, plus schema metadata. Supply a hostname matching `@@hostname`; matching hostname alone is not proof of endpoint ownership. SQL output is bounded and no whole incoming batches or database credentials are exported.

Put the ordinary webhook key in an environment variable using your normal secret-management method. Do not put the key in command-line arguments. For private trust roots, pass `--ca-file` with the operator-provided PEM certificate bundle; hostname and chain verification remain enabled. The transport uses verified HTTPS (HTTP only for loopback), rejects redirects and requires the pinned profile revision in the response.

```sh
oscar-corrtest history-qualify plan --run-id lifecycle_001 --target oscar01 --output plan.json
oscar-corrtest history-qualify run --plan plan.json --directory evidence-lifecycle_001 \
  --webhook-url https://oscar01.example/webhookreceiver/webhook/corrtest_ordinary_v1 \
  --api-key-env CORRTEST_WEBHOOK_KEY --ca-file ./oscar-ca.pem --mysql-defaults-file ./observer.cnf \
  --expected-db-host DATABASE_HOSTNAME --confirm-isolated-target oscar01 --external-cleanup
oscar-corrtest history-qualify report --directory evidence-lifecycle_001 --output lifecycle_001.zip
oscar-corrtest verify-bundle --help
```

Plan defaults are three repeated pairs, 90-second spacing and 60-second validity. Start defaults to 30 seconds after plan generation; run immediately or generate a new plan with a future `--start`. Runs cannot resume or replay. Late offers stop the campaign instead of catching up. Review the complete plan before scheduling a start up to five minutes ahead. The fixed multi-case schedule takes substantially longer than a single smoke check.

## Evidence and cleanup

Every offer is durably recorded before HTTP. An unknown HTTP outcome retains cleanup responsibility. A successful HTTP response is not a committed History-write assertion: reports require matching native callback/member/binding identities and complete write receipts. Discarded guarded/echo writes must have their expected disposition and NULL History linkage. Such receipts may intentionally have no native binding: the observer then requires their completed callback source-command chain, exact receipt/callback/member identities and matching request digests. It never infers that chain from a fingerprint. Earlier inconclusive ledgers can be recollected read-only; original evidence is retained and a late terminal observation cannot retroactively prove an earlier smoke checkpoint. Born-cleared delayed problems intentionally have no occurrence-pair record; the verifier still requires their native receipt and History evidence.

External cleanup acknowledgement is mandatory. Finite source expiry does not clear trap/manual History records. Use the normal OSCAR History clear action or its supported public API for the exact owned History IDs reported by the lane. Automatic public-clear invocation is deferred. Never delete History rows to make cleanup appear complete.

After operator cleanup:

```sh
oscar-corrtest history-qualify observe --directory evidence-lifecycle_001 \
  --mysql-defaults-file ./observer.cnf --expected-db-host DATABASE_HOSTNAME \
  --confirm-isolated-target oscar01
oscar-corrtest history-qualify report --directory evidence-lifecycle_001 --output lifecycle_001-final.zip
```

Observation cannot send alerts. It validates original target/run/database-boot provenance and only appends cleanup evidence. CLEAN requires terminal proof for every recorded native responsibility and every observed owned History row; missing or deleted evidence is UNKNOWN. A hard process crash without the final ledger record cannot be reopened by this command: retain UNKNOWN and operator evidence. Normal cancellation records an inconclusive finish. A database restart invalidates continued proof rather than silently mixing database lifetimes.

Exit codes: 0 means case PASS with proven cleanup; 1 means a behavioral FAIL; 2 means invalid invocation; 3 means INCONCLUSIVE or unavailable evidence; 4 means case PASS with cleanup still outstanding. Case verdict, cleanup and capacity are separate. Hash verification proves bundle integrity, not that target behavior passed; inspect the semantic report and retained event parts.

## Limits and capacity comparison

This lane does not qualify receiver-authorized auto-resolution (covered by OSC-416 database regression tests), managed/TL1 paths, arbitrary receipt-ID replay, retention or high-load capacity. Capacity verdict remains INCONCLUSIVE. It reports observed callback-completion latency (polling upper bound), receipt admission latency, native-pair/History counts and dispositions. It also retains presence-aware global InnoDB deadlock, row-lock wait/time and current-wait snapshots. Missing counters remain null (PARTIAL when other deltas are available, otherwise UNAVAILABLE); decreasing counters or a changed boot invalidate delta interpretation. Counter changes are retained even when receipt facts are unchanged; timestamp-only unchanged observations may be omitted, and the ledger size bound fails closed. These global counters include unrelated workload. Observed completed receipts per measurement interval is an observation rate, not exact database commit throughput or packet rate. Use the existing external resource/queue/database monitors and dashboard probes for baseline-versus-patch comparison; do not equate a functional PASS with contention eliminated.

Run the same finite schedule and external monitoring on baseline and patch. Preserve image/source identities, queue depth/drop deltas, deadlock/timeout/wait deltas, database CPU, active long statements and UI latency. Classify missing expected callback/guard branches as inconclusive and actual behavioral differences separately. Receipt cleanup and source/data retention remain outside this lane.
