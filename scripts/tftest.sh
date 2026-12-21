#!/usr/bin/env bash
# Run the offline Terraform and OpenTofu test suites.
#
# The provider is unpublished while it is pre-release, so `terraform init` cannot
# fetch `poolfuse/poolfuse` from a registry. This script builds the local binary
# into a filesystem mirror for both the Terraform and the OpenTofu provider
# addresses, writes a CLI config that serves the mirror, and runs `terraform
# test` and `tofu test` in every suite directory.
#
# The suites themselves make no API calls and need no credentials: the lifecycle
# suite mocks the provider, and the contract suites only plan (planning a lease
# with an explicit credential_id never contacts the API). A provider download for
# `coder/coder` in the template suites is the only network access, and only on
# the first init; set TF_TEST_OFFLINE_ONLY=1 to skip the template suites in a
# sandbox with no network.
#
# Usage:
#   scripts/tftest.sh                 # every suite, Terraform and OpenTofu
#   scripts/tftest.sh terraform       # Terraform only
#   scripts/tftest.sh tofu            # OpenTofu only
#   TERRAFORM=/path/to/terraform TOFU=/path/to/tofu scripts/tftest.sh
#
# The mirror directory defaults to .tests-mirror/ in the repository. Set
# TF_TEST_MIRROR to put it elsewhere; an existing one is only deleted when it is
# a mirror this script wrote, inside the repository or a mktemp directory. The
# guard lives in scripts/tftest-mirror.sh, and scripts/tftest-guard.test.sh
# proves it refuses every unsafe path.

set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$repo_root"

# shellcheck source=scripts/tftest-mirror.sh
source "$repo_root/scripts/tftest-mirror.sh"

binary_name=terraform-provider-poolfuse
provider_version=0.1.0
mirror_dir=${TF_TEST_MIRROR:-$repo_root/.tests-mirror}
cli_config=$mirror_dir/terraform.tfrc
host_os=$(go env GOOS)
host_arch=$(go env GOARCH)

install_provider() {
  local registry=$1
  local target=$mirror_dir/$registry/poolfuse/poolfuse/$provider_version/${host_os}_${host_arch}
  mkdir -p "$target"
  cp "$mirror_dir/bin/$binary_name" "$target/${binary_name}_v${provider_version}"
}

reset_mirror "$mirror_dir"
mkdir -p "$mirror_dir/bin"
go build -o "$mirror_dir/bin/$binary_name" .
install_provider registry.terraform.io
install_provider registry.opentofu.org

cat >"$cli_config" <<EOF
provider_installation {
  filesystem_mirror {
    path    = "$mirror_dir"
    include = ["registry.terraform.io/poolfuse/poolfuse", "registry.opentofu.org/poolfuse/poolfuse"]
  }
  direct {
    exclude = ["registry.terraform.io/poolfuse/poolfuse", "registry.opentofu.org/poolfuse/poolfuse"]
  }
}
EOF
export TF_CLI_CONFIG_FILE=$cli_config

suites=(
  tests/lease_create
  tests/lease_contract
)
if [[ ${TF_TEST_OFFLINE_ONLY:-0} != 1 ]]; then
  suites+=(
    examples/coder/devbox-linux
    examples/coder/agent-workspace
  )
fi

terraform_bin=${TERRAFORM:-terraform}
tofu_bin=${TOFU:-tofu}
target=${1:-both}

run_suite() {
  local tool=$1
  local dir=$2
  echo "==> $tool test $dir"
  (
    cd "$dir"
    rm -rf .terraform .terraform.lock.hcl
    "$tool" init -input=false -no-color >/dev/null
    "$tool" test -no-color
  )
}

case $target in
  both | terraform | tofu) ;;
  *)
    echo "usage: $0 [both|terraform|tofu]" >&2
    exit 2
    ;;
esac

if [[ $target == both || $target == terraform ]]; then
  command -v "$terraform_bin" >/dev/null || {
    echo "terraform not found; install it or set TERRAFORM" >&2
    exit 1
  }
fi
if [[ $target == both || $target == tofu ]]; then
  command -v "$tofu_bin" >/dev/null || {
    echo "tofu not found; install it or set TOFU" >&2
    exit 1
  }
fi

for suite in "${suites[@]}"; do
  if [[ $target == both || $target == terraform ]]; then
    run_suite "$terraform_bin" "$suite"
  fi
  if [[ $target == both || $target == tofu ]]; then
    run_suite "$tofu_bin" "$suite"
  fi
done

# The `terraform test` suites cannot drive an apply against a live HTTP fake, so
# the max_usd apply contract runs the real CLIs from Go against the same mirror.
# A missing CLI skips its subtest; both are installed in CI.
echo "==> go test: max_usd apply end-to-end ($terraform_bin, $tofu_bin)"
TF_CLI_CONFIG_FILE=$cli_config TERRAFORM=$terraform_bin TOFU=$tofu_bin \
  go test -count=1 -run '^TestLeaseMaxUSDApplyE2E$' ./internal/provider

echo "all suites passed"
