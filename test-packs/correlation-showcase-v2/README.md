# Ordinary-pattern showcase kit, v0.3.0

Seven disabled correlation rules (one per pattern: flood, co_occurrence, sequence, threshold, cross_source, persistence, parent_child) and the `corrtest_showcase_v2` receiver Mapping. `showcase.json` is the case schedule (same contract as `build_showcase.py`'s scenario). The pack replaces the showcase v2 correlation ZIP; `build_showcase.py` stays as legacy until this pack passes live.

## Standard OSCAR project pack (OSC-499)

`pack/` is the kit as one ordinary OSCAR project pack, schema 9: the receiver Mapping and seven rules in `conf/correlation-rules/`. Every rule name starts with `corrtest-` and is authored `enabled: false`. There is no CorrTest-specific installer.

**Minimum OSCAR build:** 26.4.6 or later with pack schema 9 support and the `add_correlation_source_pack.sql` migration applied (`requires_oscar: ">=26.4.6,<27.0.0"`).

Build with OSCAR's own project-pack builder (deterministic; prints the archive SHA256):

```sh
test-packs/build-kit.sh test-packs/correlation-showcase-v2 ../oscar /tmp/kits
```

Install and load on the target (as `oscar`, from the OSCAR install directory). Only do this on a disposable target such as `oscar-test.home.arpa`, or with the target owner's go-ahead:

```sh
./oscar project install corrtest_showcase-0.3.0.tar.gz --sha256 DIGEST
./oscar pack load corrtest_showcase
```

Before a run, CorrTest checks the pack load receipt: pack id, version, the content hash derived from the trusted archive, and every loaded artifact with its applied hash. It refuses a mismatch or a missing load. This only reads the target:

```sh
oscar-corrtest kit verify --archive /tmp/kits/corrtest_showcase-0.3.0.tar.gz --sha256 DIGEST --target TARGET_ID
```

Run: a scenario that needs a live rule enables it as a declared step and disables it in cleanup (`PUT /api/v1/correlation_rules/{id}` with `{"enabled": ...}`). Leave the rules disabled otherwise.

Teardown: with every kit rule disabled, unload each pack correlation rule through `POST /api/v1/correlation_rules/pack/unload` (CorrTest's `kitpack.UnloadRules` sends the receipt's load/item ids and a fresh preview live hash). `./oscar project remove corrtest_showcase` alone keeps loaded rules. A failed disable or unload leaves the run DIRTY.

