#!/usr/bin/env bash
# Proves the guard around the only `rm -rf` in the offline test flow.
#
# scripts/tftest-mirror.sh builds and deletes the provider mirror, and
# TF_TEST_MIRROR is caller-controlled, so a regression there deletes whatever the
# environment points at. Each case below fails when reset_mirror is replaced by a
# plain `rm -rf -- "$1"`.
#
# Usage: scripts/tftest-guard.test.sh

set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# shellcheck source=scripts/tftest-mirror.sh
source "$repo_root/scripts/tftest-mirror.sh"

fail=0
sandbox=$(mktemp -d)
trap 'rm -rf -- "$sandbox"' EXIT

# A fake HOME and TMPDIR keep the refusal cases from ever touching the real ones,
# so running this against a broken guard cannot delete the caller's home or /tmp.
export HOME=$sandbox/home
export TMPDIR=$sandbox/tmp
mkdir -p "$HOME" "$TMPDIR"

note() { printf '%s\n' "$*" >&2; }

# refused <label> <path> : reset_mirror must exit non-zero, say why, and leave the
# path alone.
refused() {
  local label=$1 path=$2 out
  if out=$( (reset_mirror "$path") 2>&1 ); then
    note "FAIL: ${label}: reset_mirror accepted '${path}'"
    fail=1
    return
  fi
  case $out in
    *refusing*) ;;
    *)
      note "FAIL: ${label}: expected a refusal, got: ${out}"
      fail=1
      ;;
  esac
  if [[ -n $path && -e $path ]]; then
    return 0
  fi
  if [[ -n $path ]]; then
    note "FAIL: ${label}: '${path}' was removed"
    fail=1
  fi
}

# removed <label> <path> : reset_mirror must delete the path.
removed() {
  local label=$1 path=$2
  if ! (reset_mirror "$path"); then
    note "FAIL: ${label}: reset_mirror refused '${path}'"
    fail=1
    return
  fi
  if [[ -e $path ]]; then
    note "FAIL: ${label}: '${path}' still exists"
    fail=1
  fi
}

# An existing directory that is not a mirror, inside the repository: the guard
# must refuse it even though it is inside repo_root.
not_a_mirror=$repo_root/.tests-not-a-mirror-guard
mkdir -p "$not_a_mirror"
refused "non-mirror in the repository" "$not_a_mirror"
rmdir "$not_a_mirror" 2>/dev/null || true

# A mirror-looking directory outside the repository and outside TMPDIR.
elsewhere=$sandbox/elsewhere/mirror
mkdir -p "$elsewhere"
: >"$elsewhere/terraform.tfrc"
refused "mirror outside the repository" "$elsewhere"

refused "empty path" ""
refused "root" "/"
refused "home" "$HOME"
refused "home with a trailing slash" "$HOME/"

# The two supported locations: an in-repo mirror and a mktemp directory.
in_repo=$repo_root/.tests-mirror-guard-test
mkdir -p "$in_repo"
: >"$in_repo/terraform.tfrc"
removed "in-repo mirror" "$in_repo"

mktemp_mirror=$TMPDIR/tmp.guard-test
mkdir -p "$mktemp_mirror"
: >"$mktemp_mirror/terraform.tfrc"
removed "mktemp mirror" "$mktemp_mirror"

if ((fail)); then
  note "mirror guard test failed"
  exit 1
fi
echo "mirror guard test passed"
