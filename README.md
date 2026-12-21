# PoolFuse Terraform and OpenTofu provider

Manage PoolFuse servers, SSH keys, and BYOC resources with Terraform or OpenTofu. Both use the same provider binary and the `poolfuse/poolfuse` source address, published to the Terraform Registry and the OpenTofu Registry.

PoolFuse is a product of MonoVPS, LLC.

```hcl
terraform {
  required_providers {
    poolfuse = {
      source  = "poolfuse/poolfuse"
      version = "~> 0.1.0"
    }
  }
}

provider "poolfuse" {}
```

Set `POOLFUSE_API_KEY_ID` and `POOLFUSE_API_SECRET` from your dashboard API credential. Read keys can browse the catalog, read servers and request quotes. Manage keys are required for writes. The default origin is `https://api.poolfuse.com`. Set `POOLFUSE_API_URL` to use a different origin.

The pre-rename `MONOVPS_API_URL`, `MONOVPS_API_KEY_ID` and `MONOVPS_API_SECRET` variables are still read when no `POOLFUSE_*` value is set, so existing CI jobs keep working. Every resource and data source also keeps its `monovps_*` address as an alias of the `poolfuse_*` type: an existing state file keeps working after upgrading the provider, and moving to `poolfuse_*` only renames addresses in HCL.

## Plan and provision a server

1. Choose a provider, plan, location and image from the catalog data sources.
2. Plan with `accept_quote = false` to review the hourly price, traffic terms, wallet hold and policy URLs. The provider generates the `creation_token` itself and keeps it in Terraform private state; it is never written in HCL.
3. Set `accept_quote = true` and review the plan you apply. You can also set `expected_quote_fingerprint` to pin the quote you reviewed. If the placement is unknown at plan time, a pinned fingerprint is required.

Creating a server uses funds from your prepaid wallet. Stopped servers continue to incur charges. Destroy waits for provider-confirmed absence. If the API requests traffic settlement approval, review its estimate and apply `confirm_traffic_settlement_micros` before rerunning destroy. The final reading determines the charge.

Keep the same create inputs if a server's outcome is unknown. The provider reuses the idempotency key and reads the server by its accepted ID. If the receipt stays unavailable, reconcile the original request before changing the approval or inputs.

## Provision in your cloud account with BYOC

Connect a self-service cloud account through a non-custodial relay (your provider token stays in your relay) or the vault (PoolFuse stores your key encrypted). Use the connection ID to search placements or provision a server. A lease-capable Hetzner connection also supports time-limited leases. `max_usd` optionally caps the compute reservation; without it the key's enforced budget applies. Destroy waits for confirmation of upstream server absence.

Creation tokens are generated and kept in Terraform private state, so resource blocks never need one. Keep the same inputs if a create outcome is unknown: while the apply is still running and for every later apply that starts from saved state, the provider reuses the idempotency key instead of creating a second resource. If an apply fails before state is written, Terraform discards the private token, so a lease may already exist under the failed key: the error names it, and the dashboard or CLI shows whether it was created. Set an explicit `creation_token` to make that retry replay the same request. A BYOC lease is recreated with the same token after expiry or destroy through deterministic generations, up to 64 generations per token; after that the provider names a fresh token. A BYOC server replacement names a fresh token automatically because the API reuses one resource ID per token.

`poolfuse_byok_lease` is a drop-in replacement for `hcloud_server` and `digitalocean_droplet` blocks: `name`, `server_type`/`size`/`plan`, `image`, `location`/`region`, `ssh_keys`, `user_data` and `labels` are accepted with native cloud slugs, plus `max_usd` and `ttl`. Set `cloud = "hetzner"` (or `pool = "<connection label>"`) instead of a `credential_id` to use the account's only validated connection for that cloud; an ambiguous match fails the plan instead of picking one.

## Reference

| Kind | Name |
| --- | --- |
| Resource | [poolfuse_server](docs/resources/server.md) |
| Resource | [poolfuse_ssh_key](docs/resources/ssh_key.md) |
| Resource | [poolfuse_byok_credential](docs/resources/byok_credential.md) |
| Resource | [poolfuse_byok_server](docs/resources/byok_server.md) |
| Resource | [poolfuse_byok_lease](docs/resources/byok_lease.md) |
| Data source | [poolfuse_plans](docs/data-sources/plans.md) |
| Data source | [poolfuse_locations](docs/data-sources/locations.md) |
| Data source | [poolfuse_images](docs/data-sources/images.md) |
| Data source | [poolfuse_server](docs/data-sources/server.md) |
| Data source | [poolfuse_byok_credentials](docs/data-sources/byok_credentials.md) |
| Data source | [poolfuse_byok_placement](docs/data-sources/byok_placement.md) |

Each of these is also registered under its pre-rename `monovps_*` address.

See the [provider configuration](docs/index.md) and [HCL examples](examples/).

## Coder templates

Two ready-to-push Coder templates provision a workspace on a BYOC lease, so the
server runs in the customer's own cloud account:

| Template | Defaults | What it adds |
| --- | --- | --- |
| [`examples/coder/devbox-linux`](examples/coder/devbox-linux/) | `cpx22`, `8h`, `max_usd = "2.00"` | devbox, direnv and code-server |
| [`examples/coder/agent-workspace`](examples/coder/agent-workspace/) | `cpx31`, `4h`, `max_usd = "3.00"` | Node 22, pnpm and a persistent tmux session for agent runs |

Both ship an offline `*.tftest.hcl` suite and follow the
[coder/registry contribution format](https://github.com/coder/registry/blob/main/CONTRIBUTING.md);
see [examples/coder](examples/coder/README.md) for the push and submission steps.

## Build and test

```sh
go build ./...
go vet ./...
go test ./...
TF_ACC=1 go test -count=1 -run '^TestAcc' ./internal/provider
TF_ACC=1 TF_ACC_TERRAFORM_PATH="$(command -v tofu)" go test -count=1 -run '^TestAcc' ./internal/provider
scripts/tftest.sh
```

`scripts/tftest.sh` runs the native Terraform and OpenTofu test suites
(`tests/` plus the two Coder templates) with both CLIs and no credentials: it
builds the local provider into a filesystem mirror, then runs `terraform test`
and `tofu test` in every suite that plans or mocks the provider. See
[tests/README.md](tests/README.md) for what each suite pins and which parts of
the contract only the Go suites can reach.

The acceptance tests run the CLI against an in-process fake API bound to loopback. Registry releases are built and signed when a version tag is pushed after release credentials have been configured.

The live test against a real relay and cloud account, including the cleanup and orphan check, is
[documented here](docs/live-test.md).

## License

The provider is released under the [MPL-2.0](LICENSE) license.

© 2026 MonoVPS, LLC. PoolFuse is a product of MonoVPS, LLC (Delaware File No. 10087251).
