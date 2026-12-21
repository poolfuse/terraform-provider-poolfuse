#!/usr/bin/env bash
# The guarded removal of the offline provider mirror.
#
# Sourced by scripts/tftest.sh (which builds the mirror) and by
# scripts/tftest-guard.test.sh (which proves every refusal below). TF_TEST_MIRROR
# is caller-controlled, so this is the only `rm -rf` in the test flow and it only
# ever removes a directory this script wrote: the path has to carry the
# terraform.tfrc marker and resolve inside the repository or inside a mktemp
# directory. An empty, mistyped or unrelated path is never deleted.
#
# The caller must set repo_root to the absolute repository path.

reset_mirror() {
  local dir=$1 parent base resolved
  case $dir in
    "" | "/" | "$HOME" | "$HOME/")
      echo "refusing to remove mirror directory '${dir}'" >&2
      exit 1
      ;;
  esac
  if [[ ! -e $dir ]]; then
    return 0
  fi
  if [[ ! -d $dir || ! -f $dir/terraform.tfrc ]]; then
    echo "refusing to remove '$dir': it is not a tftest mirror (no terraform.tfrc marker)" >&2
    exit 1
  fi
  parent=$(cd "$(dirname -- "$dir")" && pwd -P)
  base=$(basename -- "$dir")
  resolved=$parent/$base
  case $resolved in
    "$repo_root"/* | "${TMPDIR:-/tmp}"/tmp.*) ;;
    *)
      echo "refusing to remove '$resolved': set TF_TEST_MIRROR inside the repository (for example .tests-mirror) or to a mktemp directory" >&2
      exit 1
      ;;
  esac
  rm -rf -- "$resolved"
}
