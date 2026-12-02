# Ordinary History guard qualification

`history-qualify guard-plan` creates a closed seven-source operator plan for three cases: receipt echo, stale echo, and older clear segmentation. It uses the pinned `corrtest_ordinary_v1` receiver through normal ingress. It does not accept arbitrary labels or schedule overrides, write to MySQL, or change admission policy.

```sh
oscar-corrtest history-qualify guard-plan --run-id RUN --target ISOLATED --output plan.json
```

Run the generated plan with the existing `history-qualify run` options, including the verified HTTPS receiver, profile key environment reference, private read-only MySQL defaults, expected database host, target acknowledgement and `--external-cleanup`. Use the existing `report` and read-only `observe` commands afterward. Keep source credentials outside bundles and the CorrTest service.

The first two cases use severity variants with the same OSCAR identity but distinct native fingerprints. The older-clear case keeps severity and full consolidation identity constant, varying the raw SNMP uptime label and matching annotation; the second source has an older wall/device clock. Actual callback policy evidence must prove the installed identity exclusions. The tool does not install fingerprint overrides.

Each phase waits for a committed predecessor History record and its native terminal callback. It records the verified prerequisite and planned offer before sending. Offers occur at least two seconds after the observation, never before the immutable source timestamp, and expire ten seconds after the planned offer. Each case has a fixed 180-second budget. Missing proof, late collection, changed database boot or cancellation stops dependent offers and retains responsibility. There is no catch-up or resume/resend mode.

PASS requires actual complete `receipt_echo_guarded` or `stale_echo_guarded` writes with NULL History, terminal callback proof for every variant and unchanged projected checkpoint fields. Older-clear PASS additionally requires full persisted stable-label/notifier/fingerprint identity equality and two separate resolved segments with exact clocks. HTTP acceptance alone is insufficient. The checkpoint includes resolution time, occurrence count, severity, clear count/evidence clock, first/last time, device clock and full persisted labels; it is not a comparison of every database column.

Normal source admission can suppress a variant before History, including native or NATS deduplication. Distinct native identity does not guarantee a new History write. Such missing intended dispositions remain INCONCLUSIVE; never relax the oracle to make the run pass. This lane proves semantics, not production throughput or transaction overlap.

Cleanup remains external through supported operator paths. Read-only recollection must prove every retained History and native responsibility terminal; missing evidence is UNKNOWN. Recollection does not change the original qualification verdict. Exported evidence uses the `history-guard-variants` scenario identity and preserves the exact phase, offer and observation ledger.
