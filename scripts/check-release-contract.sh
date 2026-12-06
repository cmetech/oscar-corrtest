#!/bin/sh
set -eu

for workflow in .github/workflows/ci.yml .github/workflows/release.yml; do
  grep -q 'make clean release-gate' "$workflow" || {
    printf 'workflow does not run the clean release gate: %s\n' "$workflow" >&2
    exit 1
  }
done

for asset_fragment in darwin_amd64.tar.gz darwin_arm64.tar.gz windows_amd64.zip; do
  grep -Fq "$asset_fragment" .github/workflows/ci.yml || {
    printf 'GitHub CI artifact set omits %s\n' "$asset_fragment" >&2
    exit 1
  }
done
grep -Fq 'dist/*.zip' .gitlab-ci.yml || {
  printf '%s\n' 'GitLab artifact/release lanes omit Windows ZIP assets' >&2
  exit 1
}
release_gate=$(sed -n '/^release-gate:/,/^$/p' Makefile)
for gate in installer-posix-check release-script-check package-content-check reproducible-check; do
  printf '%s\n' "$release_gate" | grep -q "$gate" || {
    printf 'offline release gate omits %s\n' "$gate" >&2
    exit 1
  }
done

release_workflow=.github/workflows/release.yml
grep -q '^    tags:$' "$release_workflow" || {
  printf '%s\n' 'release workflow is not triggered by pushed tags' >&2
  exit 1
}
grep -Fq '      - "v*.*.*"' "$release_workflow" || {
  printf '%s\n' 'release workflow does not accept semantic version tag candidates' >&2
  exit 1
}
for contract in \
  '^  verify:' \
  '^  windows-smoke:' \
  '^    runs-on: windows-2025$' \
  '^    needs: verify$' \
  '^  publish:' \
  '^    needs: \[verify, windows-smoke\]$' \
  'scripts/test-install-windows.ps1' \
  'actions/upload-artifact@[0-9a-f]\{40\}' \
  'actions/download-artifact@[0-9a-f]\{40\}'
do
  grep -q "$contract" "$release_workflow" || {
    printf 'release workflow is missing contract: %s\n' "$contract" >&2
    exit 1
  }
done
for contract in \
  'gh release view "$GITHUB_REF_NAME"' \
  'gh release upload "$GITHUB_REF_NAME"' \
  '--clobber'
do
  grep -Fq -- "$contract" "$release_workflow" || {
    printf 'release workflow is not retry-safe; missing: %s\n' "$contract" >&2
    exit 1
  }
done
repository_contexts=$(grep -Fc -- '--repo "$GITHUB_REPOSITORY"' "$release_workflow" || true)
if [ "$repository_contexts" -ne 3 ]; then
  printf 'every gh release command needs explicit repository context; found %s of 3\n' "$repository_contexts" >&2
  exit 1
fi
for asset in \
  linux_amd64.tar.gz \
  linux_arm64.tar.gz \
  darwin_amd64.tar.gz \
  darwin_arm64.tar.gz \
  windows_amd64.zip \
  SHA256SUMS
do
  count=$(grep -c "$asset" "$release_workflow" || true)
  if [ "$count" -lt 2 ]; then
    printf 'release workflow does not transfer and publish %s\n' "$asset" >&2
    exit 1
  fi
done

# GitLab splits the release gate into jobs; scripts/gitlab_ci_contract_test.go
# proves the split covers every leaf. Spot-check the slowest leaves here.
for gate in test-race-runtime test-race-others installer-posix-check reproducible-check; do
  grep -q "make .*$gate" .gitlab-ci.yml || {
    printf 'GitLab pipeline omits release-gate leaf %s\n' "$gate" >&2
    exit 1
  }
done
grep -q 'COPY --from=build --chown=65532:65532 /var/lib/oscar-corrtest /var/lib/oscar-corrtest' Containerfile || {
  printf '%s\n' 'scratch image does not contain an owned writable state directory' >&2
  exit 1
}
grep -q '^CMD \["help"\]$' Containerfile || {
  printf '%s\n' 'container default must be non-networking help' >&2
  exit 1
}

timer_output=$(
  go test -count=1 ./internal/scenario -run 'TestCommittedJSONSchemaMatchesGenerator'
  go test -count=1 ./internal/compiler -run 'TestCompiledObservationWindowsCoverDecisionAndEvidenceLag'
  go test -count=1 ./internal/runner -run 'TestTimerStimulusScheduleIsDurableBeforeWaiting|TestRunnerExecutesEveryBuiltinPatternThroughOneCoordinator|TestPlanMaxDurationStopsInjectionAndRunsDetachedCleanup'
)
printf '%s\n' "$timer_output"
if printf '%s\n' "$timer_output" | grep -q '\[no tests to run\]'; then
  printf '%s\n' 'timer gate selected no tests in at least one package' >&2
  exit 1
fi

if sed -n '/^release-gate:/,/^$/p' Makefile | grep -q 'live-qualification'; then
  printf '%s\n' 'offline release gate must not depend on live qualification' >&2
  exit 1
fi
if (unset OSCAR_CORRTEST_LIVE_TARGET_ID OSCAR_CORRTEST_LIVE_PHASE_B_ACK OSCAR_CORRTEST_LIVE_DISPOSABLE_ACK; OSCAR_CORRTEST_BIN=/bin/false ./scripts/live-qualification.sh >/dev/null 2>&1); then
  printf '%s\n' 'live qualification did not fail closed before network access' >&2
  exit 1
fi
