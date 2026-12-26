# Terraform and OpenTofu test suites

Offline suites for the PoolFuse provider, written with Terraform's native test
framework. Every suite runs with both `terraform test` and `tofu test`, makes no
API calls, and needs no PoolFuse credential, relay or cloud account.

```sh
scripts/tftest.sh              # every suite, Terraform and OpenTofu
scripts/tftest.sh terraform    # Terraform only
scripts/tftest.sh tofu         # OpenTofu only
```

The script builds the local provider into a filesystem mirror for both provider
addresses (`registry.terraform.io/poolfuse/poolfuse` and
`registry.opentofu.org/poolfuse/poolfuse`), writes a CLI config that serves it,
and runs each suite. The only network access is a one-time provider download for
`coder/coder` in the template suites; set `TF_TEST_OFFLINE_ONLY=1` to skip those
two suites in a sandbox with no network.

## Suites

| Suite | Tooling | What it pins |
| --- | --- | --- |
| [`tests/lease_create`](lease_create/) | `mock_provider` + `mock_resource` | The drop-in lease shape: native `hcloud_server` attribute names, native plan/image/location slugs, a `ttl` duration, a `max_usd` ceiling, no `creation_token` in HCL, and one create/replan cycle. |
| [`tests/lease_contract/aliases.tftest.hcl`](lease_contract/aliases.tftest.hcl) | Real provider, `command = plan` | `server_type`/`size`/`plan` → `plan_id`, `image` → `image_id`, `location` → `region`, `name` → `hostname`, `ssh_keys` → `ssh_public_keys`, and native cloud slugs passing through unrewritten. |
| [`tests/lease_contract/ttl.tftest.hcl`](lease_contract/ttl.tftest.hcl) | Real provider, `command = plan` | `ttl` as a duration string inside the API window: `5m` → 300 s, `720h` → 2592000 s, plus `90m` and `1h30m`. |
| [`tests/lease_contract/max_usd.tftest.hcl`](lease_contract/max_usd.tftest.hcl) | Real provider, `command = plan` | The decimal ceiling survives planning digit for digit, including the 6 decimal places the API keeps (micro-dollars) and a whole number. |
| [`tests/lease_contract/creation_token.tftest.hcl`](lease_contract/creation_token.tftest.hcl) | Real provider, `command = plan` | A written `creation_token` is kept and is stable across plans; a block without one plans normally. |
| [`examples/coder/devbox-linux`](../examples/coder/devbox-linux/devbox-linux.tftest.hcl) | `mock_provider` (Coder and PoolFuse) | Template defaults (8h, 2.00 USD, cpx22), BYOC connection selection, workspace-name normalisation (dotted, `_x_`-padded and one-character names), owner key installation, agent and code-server wiring. |
| [`examples/coder/agent-workspace`](../examples/coder/agent-workspace/agent-workspace.tftest.hcl) | `mock_provider` (Coder and PoolFuse) | Template defaults (4h, 3.00 USD, cpx31), workspace-name normalisation (dotted, `_x_`-padded and one-character names), Node/tmux wiring. |

The contract suites point the provider at `http://127.0.0.1:1`, a loopback origin
nothing listens on, so an accidental plan-time API call fails loudly instead of
reaching production. Planning a lease that names its connection with
`credential_id` never contacts the API; only `cloud`/`pool` resolution reads the
connection list, and those suites do not use it.

## What `terraform test` cannot express

Two parts of the contract are pinned by Go tests instead, because the native
framework cannot attribute them to a run block:

- **Rejections from provider validators.** `expect_failures` only absorbs
  diagnostics that carry a check-rule origin (Terraform's
  `internal/moduletest/run.go` matches `addrs.DiagnosticOriginatesFromCheckRule`),
  and a provider attribute validator carries none. A run that expects a rejection
  fails with `Missing expected failure` while the real error is printed anyway.
  The lifetime bounds (299/604801 seconds), the `max_usd` decimal grammar, the
  `creation_token` grammar and the initial-access rule are covered by
  `internal/provider/lease_validation_test.go` through the protocol server's
  `ValidateResourceConfig`, which is the same layer Terraform calls.
- **Import.** The native test framework has no import step. Import is covered by
  `internal/provider/lease_import_test.go` (import RPC plus the read that
  follows, for both the `poolfuse_byok_lease` and `monovps_byok_lease`
  addresses) and by the CLI acceptance suite for the configured lifecycle
  (`TF_ACC=1 go test -run '^TestAcc' ./internal/provider`).

Plan-modifier rejections (conflicting aliases, `ttl` disagreeing with
`ttl_seconds`, missing placement, oversized `user_data`, label rules) are covered
by `internal/provider/ux_test.go` at the same plan-modifier level, not through
`expect_failures`.

## Running the suites in CI

`.github/workflows/ci.yml` runs `scripts/tftest.sh` with Terraform and OpenTofu
installed, after `go build`/`go vet`/`go test`. The Go job keeps the provider
unit, protocol and acceptance suites.
