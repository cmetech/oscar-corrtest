# Development

## Requirements

- Go 1.27.4 or newer
- GNU Make
- Git
- GNU tar for release packaging (`tar` on Linux, commonly `gtar` from Homebrew on macOS)
- `sha256sum` or `shasum`

The canonical module path is `github.com/cmetech/oscar-corrtest`. GitHub is the canonical source location; the same repository can be mirrored to GitLab without changing module imports or build commands.

No Python, Node, Docker, frontend toolchain, OSCAR source checkout, or CGO is required for a normal build. Race tests intentionally enable CGO because Go's race detector requires it.

## Make targets

| Target | Purpose |
|---|---|
| `tools` | Install pinned `gosec` and `govulncheck` binaries into `.tools/` |
| `fmt-check` | Fail when committed Go files are not formatted |
| `mod-check` | Verify modules, tidy them, and fail on module-file drift |
| `vet` | Run `go vet` over every package |
| `security` | Run the pinned static and vulnerability scanners |
| `test` | Run the complete test suite without cached results |
| `test-race` | Run the complete suite with the race detector (30-minute per-package limit for the expanded SQLite/runner suite) |
| `plan2-gate` | Run focused configuration, migration/WAL/recovery, artifact/report, backup, runtime, and UI tests |
| `plan3-gate` … `plan7-gate` | Run focused qualification for each correlation delivery plan |
| `build` | Build the host binary in `bin/` with linker metadata |
| `cross` | Build CGO-free Linux amd64/arm64, macOS amd64/arm64, and Windows amd64 executables |
| `package` | Produce deterministic tar/gzip and Windows ZIP release archives |
| `checksums` | Write a deterministically ordered `dist/SHA256SUMS` |
| `installer-posix-check` | Exercise the checksum-verifying installer against a real host archive |
| `release-script-check` | Exercise guarded tagging against disposable Git repositories and remotes |
| `archive-mod-check` | Verify and check module tidiness without requiring Git metadata |
| `standalone-check` | Build and test from `git archive` with isolated caches and no parent source dependency |
| `ci-core` | Run formatting, module, vet, security, test, race, and host-build gates |
| `ci` | Install tools, run core and standalone gates, package, and checksum sequentially |
| `release-gate` | Run CI (which already covers every plan gate's packages), the release contract, archive-content checks, and package reproducibility |
| `live-qualification` | Explicitly opt in to all-eight-pattern testing against a disposable Phase-B OSCAR target; never runs from offline CI |
| `clean` | Remove generated files beneath `bin/` and `dist/` |

Both GitHub Actions and GitLab CI/CD call these Make targets rather than duplicating Go commands in YAML.

## Reproducible builds

Build metadata is derived from the current Git commit. `SOURCE_DATE_EPOCH` uses
the commit timestamp. Release archives stage the executable, README,
installation/operator/built-in/schema documentation, systemd unit, and
Containerfile beneath an `oscar-corrtest/` directory. GNU tar/gzip normalizes
the Linux/macOS archives; the repository's Go ZIP writer normalizes Windows
member order, modes, and timestamps.

```bash
make package checksums
```

Running the command again at the same commit must produce identical archive checksums.

## Local server

```bash
make build
./bin/oscar-corrtest serve --listen 127.0.0.1:8787 --data-dir /tmp/oscar-corrtest-state
```

Omit `--listen` to use the unauthenticated, directly reachable
`0.0.0.0:8787` default. The explicit loopback command above is useful for
local-only development. The UI has no login; machine-only bearer mode and
trusted-proxy policy remain available. See `docs/operator.md`.

## SQLite and evidence development

The pinned `modernc.org/sqlite` driver is CGO-free and embeds a SQLite release newer than the required 3.51.3 floor. Its coupled `modernc.org/libc` version must remain exactly aligned with the driver's `go.mod`. Both CI systems cache from `go.sum`.

Runtime state has this layout:

```text
data-dir/
  corrtest.db
  corrtest.db-wal
  corrtest.db-shm
  runs/<run-id>/...
```

SQLite uses WAL, `foreign_keys=ON`, `busy_timeout=5000`, and `synchronous=FULL`. Keep it on a local filesystem. Migrations are embedded, ordered, transactionally applied, and checksum-verified. Do not edit an applied migration; add the next numbered file.

Artifact paths are application-generated, relative, traversal-checked, atomically published, and SHA-256 verified. Missing, pending, or changed files remain visible as integrity warnings. Portable exports contain canonical JSON, the immutable plan, events, offline HTML, JUnit, and a SHA-256 manifest.

At process startup, any active run is marked `INTERRUPTED` and receives one recovery event. Alert injection is never silently resumed. Cleanup retry reads a rule back by its returned ID and verifies the exact run-owned name/description before deletion.

The supported online backup command coordinates with WAL and refuses overwrite:

```bash
./bin/oscar-corrtest backup --data-dir /tmp/oscar-corrtest-state --output /tmp/corrtest-backup.db
```

The database backup excludes evidence directories. Back up the complete state directory or export the terminal runs that must remain portable.

## Service and release gates

The example `packaging/oscar-corrtest.service` requires operators to provision
an `oscar-corrtest` system user and group. Its wildcard listener matches the
application default and requires an appropriate test-network firewall.
`StateDirectory=` and `ConfigurationDirectory=` provide the only writable
service locations while `ProtectSystem=strict` remains enabled. The user-scoped
installers do not install this unit.

## Creating a GitHub release

Configure `origin` to the public `cmetech/oscar-corrtest` GitHub repository,
merge the intended release commit to protected `main`, and keep the worktree
clean. The normal release path is an annotated semantic-version tag pushed to
GitHub:

```bash
git switch main
git pull --ff-only origin main
git tag -a v1.2.3 -m "OSCAR Correlation Test Harness v1.2.3"
git push origin refs/tags/v1.2.3
```

The tag push triggers GitHub Actions. CI independently runs the complete release
gate, cross-compiles every supported platform archive, runs the Windows
installer smoke test, verifies checksums, and creates the GitHub Release. A
workflow retry safely replaces the verified assets on an existing release.

`scripts/release.sh` remains available as an optional guarded preflight. It
checks that local `HEAD` equals `origin/main`, rejects tag and release
collisions, runs the same release gate locally, verifies the complete asset set,
then creates and pushes only the annotated tag:

```bash
./scripts/release.sh v1.2.3
```

Neither path pushes application commits. If the direct tag path is used, no
local build or packaging command is required.

Before creating the first real semantic tag on either remote, confirm GitHub release permissions and branch protection, then confirm the GitLab `CI_JOB_TOKEN` can upload package-registry assets and create release links. Local workflow validation cannot prove those remote settings.

GitHub runs `make clean release-gate`. GitLab splits the same leaves into
parallel `lint`, `unit`, `race`, `runtime`, `runtime-race` and `packaging` jobs:
on `main` and `v*` tags every job runs; on other branches a job runs only when
its paths differ from `main`, and a newer push cancels the older pipeline.
`scripts/gitlab_ci_contract_test.go` keeps the split equal to the release gate.
GitLab `package` consumes the `packaging` job's archives instead of rebuilding
through a weaker lane. The live qualification target is intentionally absent from both workflow
graphs.
