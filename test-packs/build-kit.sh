#!/usr/bin/env bash
# Build one CorrTest kit as a standard OSCAR project pack with OSCAR's own builder.
# usage: test-packs/build-kit.sh <kit-dir> <oscar-checkout> <output-dir> [oscar-version]
set -euo pipefail
kit=$(cd "$1" && pwd); oscar=$(cd "$2" && pwd); out=$(mkdir -p "$3" && cd "$3" && pwd); ver=${4:-26.4.6}
id=$(sed -n 's/^id: *//p' "$kit/pack/pack.source.yml")
version=$(sed -n 's/^version: *"\{0,1\}\([^"]*\)"\{0,1\}$/\1/p' "$kit/pack/pack.source.yml")
common=$(mktemp -d); trap 'rm -rf "$common"' EXIT
mkdir -p "$common/ansible"; echo "OSCAR_VERSION=$ver" > "$common/versions.env"
# Kits carry configuration only, so an empty common estate is the whole validation context.
cd "$oscar/oscar-util/scripts"
OSCAR_PROJECT_VERSIONS_FILE="$common/versions.env" OSCAR_PROJECT_COMMON_TASK_ROOTS="$common" \
OSCAR_PROJECT_COMMON_FABFILE_ROOTS="$common" OSCAR_PROJECT_COMMON_SCRIPT_ROOTS="$common" \
OSCAR_PROJECT_COMMON_ANSIBLE_ROOT="$common/ansible" \
  python3 -m project_pack.cli pack "$kit/pack" --output "$out/$id-$version.tar.gz"
