# Live test

The offline suite runs the provider against an in-process fake API. This run proves the same
resources against `https://api.poolfuse.com`, a real relay and a real Hetzner (or DigitalOcean)
account. It is the evidence DECISIONS §11 asks for before the provider is published to the
`poolfuse` org.

A run applies **one** BYOC lease (`poolfuse_byok_lease`) with a 15 minute lifetime (default),
checks that it reaches `running` with an address, destroys it, and proves provider-confirmed
absence. It never creates a managed server, so no wallet funds are spent and no card is charged.
The lease deadline is the backstop if the process dies.

## Prerequisites

1. A lease-capable cloud connection in PoolFuse (dashboard → Providers → the connection → lease
   capability). The provider only talks to PoolFuse; the cloud token stays in the relay or vault.
2. A PoolFuse API key with the **byok-lease** preset and a budget (lifetime, monthly or daily), or
   set `TF_LIVE_MAX_USD`. A key without a budget needs `TF_LIVE_MAX_USD`.
3. One OpenSSH public key.
4. A plan, region and image the connection supports. Confirm with
   `npx --yes --package @poolfuse/cli -- poolfuse lease offers --credential <id> --image <image> --ttl 15m --json`.
5. Go 1.25+ and Terraform 1.14+ or OpenTofu on the host. The plugin-testing harness finds
   `terraform` on `PATH`; set `TF_ACC_TERRAFORM_PATH` to use OpenTofu.

## Environment

| Name | Required | Example | Meaning |
| --- | --- | --- | --- |
| `POOLFUSE_LIVE` | yes | `1` | Gate for the live tests in `internal/provider/live_test.go`. |
| `TF_ACC` | yes | `1` | The plugin-testing harness refuses to run acceptance tests without it. |
| `POOLFUSE_API_URL` | no | `https://api.poolfuse.com` | Defaults to production. Must be an origin and HTTPS. |
| `POOLFUSE_API_KEY_ID` | yes | `key_...` | Key ID from the dashboard. |
| `POOLFUSE_API_SECRET` | yes | | Key secret. Never commit it or echo it. |
| `TF_LIVE_BYOK_CREDENTIAL_ID` | yes | `00000000-0000-4000-8000-...` | Lease-capable connection ID. |
| `TF_LIVE_REGION` | yes | `fsn1` | Provider region or location ID. |
| `TF_LIVE_PLAN` | yes | `cx23` | Provider plan ID. |
| `TF_LIVE_IMAGE` | yes | `debian-13` | Provider image ID. |
| `TF_LIVE_SSH_PUBLIC_KEY` | yes | `ssh-ed25519 AAAA...` | Installed on the leased server. |
| `TF_LIVE_TTL_SECONDS` | no | `900` | 300–2592000. Default 900 (15 minutes). |
| `TF_LIVE_MAX_USD` | no | `0.10` | Per-lease ceiling. Omit to use the key budget. |

The same variables work for DigitalOcean: point `TF_LIVE_BYOK_CREDENTIAL_ID` at the DigitalOcean
connection and use its region, plan and image IDs.

## Run

```sh
# 1. Offline proof first. Both must be clean.
GOMAXPROCS=2 nice -n 10 go vet ./...
GOMAXPROCS=2 nice -n 10 go vet -tags live ./...
GOMAXPROCS=2 nice -n 10 go test ./...
TF_ACC=1 GOMAXPROCS=2 nice -n 10 go test -count=1 -run '^TestAcc' ./internal/provider

# 2. Live lease lifecycle, with the variables above exported.
TF_ACC=1 GOMAXPROCS=2 nice -n 10 go test -tags live -timeout 40m -count=1 -run '^TestAccLiveByokLease$' -v ./internal/provider
```

Expected lines (timings vary):

```text
=== RUN   TestAccLiveByokLease
--- PASS: TestAccLiveByokLease (74.12s)
    live_test.go:...: live-tf destroyed lease=l0f... confirmed absent
    live_test.go:...: live-tf result=pass lease=l0f... token=mcbp-lt-tf-... ttl=900s
```

The test checks `state = running`, a non-empty `id`, `ipv4` and `expires_at`, and
`absence_confirmed = false` while it runs. Destroy must wait for provider-confirmed absence, and the
test re-reads the lease after the harness destroys it: it polls for up to five minutes, fails on
`failed`/`needs_attention`, and fails if the lease is still visible. A destroy that returns while
the server still exists is a stop-the-release failure. The `-timeout 40m` covers the apply, the
lease lifetime and the destroy polling with room to spare.

A second apply with the same `creation_token` after destroy would create a new generation of the
same lease; that behaviour is covered offline. Do not reuse the token manually in a live run.

## Cleanup and orphan check

`resource.Test` destroys the lease even when a check fails, and `CheckDestroy` plus the final
re-read prove absence. If the process itself dies, the lease TTL is the only backstop: run the
orphan check after any failed or interrupted run and resolve what it reports by hand. Prove
absence independently after every run:

```sh
POOLFUSE_LIVE=1 POOLFUSE_API_KEY_ID=... POOLFUSE_API_SECRET=... \
  GOMAXPROCS=2 nice -n 10 go test -tags live -timeout 10m -count=1 -run '^TestLiveByokLeaseOrphans$' -v ./internal/provider
```

Expected on a clean account: `live-tf orphans=0` and PASS. Any lease listed as `orphans=...` needs
an operator: inspect it in the dashboard, check the cloud account for the server, and resolve or
delete it there. The test never deletes a lease it did not create.

A second opinion that does not use this provider's code:

```sh
npx --yes --package @poolfuse/cli -- poolfuse lease list --json
```

None of the leases created by the run (`creation_token` starting `mcbp-lt-tf-`) should be
`provisioning`, `running`, `deleting`, `overdue` or `needs_attention`.

## Failure triage

| Symptom | Meaning | Action |
| --- | --- | --- |
| Plan fails on `max_usd` | the key has no budget and `TF_LIVE_MAX_USD` is unset | Set the key budget or the variable. |
| `422 lease_ttl_out_of_range` | the relay advertises a lower maximum | Use a shorter TTL or upgrade the relay. |
| `409 relay_upgrade_required` | the relay does not support the lease protocol | Upgrade the relay before retrying. |
| `404` on create | connection ID or placement is wrong, or the key lacks lease access | Re-read the connection and key presets. |
| `needs_attention` | the control plane halted the lease and will not retry teardown | Check the server in the cloud account, then contact PoolFuse support. |
| destroy returns but the server exists | delete did not wait for confirmed absence | Stop the release and report the lease ID. |

## OpenTofu

Set `TF_ACC_TERRAFORM_PATH="$(command -v tofu)"` for both the offline acceptance run and the live
run. The provider binary is the same; only the CLI harness changes.
