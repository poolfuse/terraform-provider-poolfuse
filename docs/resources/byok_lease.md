---
page_title: "poolfuse_byok_lease Resource"
description: |-
  Provision a time-limited server in a BYOC connection, with hcloud_server and digitalocean_droplet compatible attributes.
---

# poolfuse_byok_lease

Create a server through a lease-capable BYOC connection. The lease reserves compute for the requested lifetime, so a forgotten environment cannot bill indefinitely. The provider waits for the lease to reach `running`. When the lease expires or is destroyed, a subsequent apply creates a new lease through deterministic generations.

The resource accepts the native attribute names used by `hcloud_server` and `digitalocean_droplet`, so an existing block usually drops in after renaming the resource type and replacing the provider token with a PoolFuse BYOC connection.

## Example usage: drop-in replacement for `hcloud_server`

```hcl
# Before:
# resource "hcloud_server" "web" {
#   name        = "web-01"
#   server_type = "cpx22"
#   image       = "debian-13"
#   location    = "fsn1"
#   ssh_keys    = [hcloud_ssh_key.operator.name]
#   user_data   = file("cloud-init.yaml")
#   labels      = { environment = "production" }
# }

resource "poolfuse_byok_lease" "web" {
  cloud       = "hetzner"            # only validated Hetzner connection on the account
  name        = "web-01"
  server_type = "cpx22"
  image       = "debian-13"
  location    = "fsn1"
  ssh_keys    = [var.operator_public_key]
  user_data   = file("cloud-init.yaml")
  labels      = { environment = "production" }
  ttl         = "8h"
  max_usd     = "1.50"
}
```

A `digitalocean_droplet` block maps the same way: use `size`, `region` and `image`.

## Example usage: explicit connection and lifetime

```hcl
resource "poolfuse_byok_lease" "build" {
  credential_id   = var.credential_id
  hostname        = "build-lease"
  region          = "fsn1"
  plan_id         = "cx23"
  image_id        = "ubuntu-24.04"
  ssh_public_keys = [var.ssh_public_key]
  ttl_seconds     = 1800
  max_usd         = "0.10"
}
```

No `creation_token` is needed in either example: the provider generates one.

## Native attribute aliases

| Canonical attribute | Native aliases | Notes |
| --- | --- | --- |
| `hostname` | `name` | 3–63 lowercase letters, digits or hyphens. Generated when omitted. |
| `plan_id` | `server_type`, `size`, `plan` | Native plan slugs are accepted as-is: `cpx22`, `s-2vcpu-4gb`, `t3.medium`, `e2-standard-2`, `DEV1-S`. |
| `image_id` | `image` | Native image slugs are accepted as-is. The API resolves catalog slugs to the native image id. |
| `region` | `location` | Provider location or region slug, such as `fsn1`. |
| `ssh_public_keys` | `ssh_keys` | The values are installed as SSH public keys. |
| `ttl_seconds` | `ttl` | `ttl` is a duration string: `"3h"`, `"90m"`, `"1h30m"`. |

`user_data` matches `hcloud_server` and `digitalocean_droplet`; `labels` matches `hcloud_server` (DigitalOcean calls them `tags`, so rename that attribute). `max_usd` is specific to PoolFuse and bounds the lease's compute reservation.

Combining an alias with its canonical attribute is allowed only when both name the same value. Set the same or keep one; a differing pair fails the plan with a conflict diagnostic. Setting two aliases of the same field, such as `server_type` and `size`, is always a conflict.

### Keep the spelling you created with

Pick one spelling per field when the lease is created and keep it. SSH keys and the password are create-only, and once a lease records its initial access, any change to the configured access attributes replaces it. State records the keys you created with under both `ssh_keys` and `ssh_public_keys`, so switching from one spelling to the other moves the alias between set and unset: the plan shows **forces replacement** and the server is re-created, even when the key is identical. Change the spelling only when you already intend to replace the lease. `ttl` behaves the same way for a different reason: it is a create-time alias the read API never returns, so after an import only the canonical `ttl_seconds` plans cleanly and adding `ttl` replaces the lease (see [Import](#import)).

### Connection selection

Set one of:

- `credential_id` — the BYOC connection ID, as before.
- `cloud` — the provider key, for example `"hetzner"` or `"digitalocean"`. The provider uses the account's only validated connection for that cloud. If several match, plan fails and lists them; it never picks one silently.
- `pool` — the connection's label, optionally combined with `cloud` to narrow the match.

`credential_id` may be combined with `cloud` or `pool`; the provider verifies they agree. A connection created by `poolfuse_byok_credential` in the same apply is resolved during apply, so a first plan only warns that the connection is not resolved yet.

## Creation token

The provider generates a `creation_token`, keeps it in Terraform's private state, and reuses it once state has been saved. You never have to write it.

- The token seeds one idempotency key per lease generation; the provider skips confirmed terminal generations and stops at the first lease that is still usable.
- A `creation_token` in HCL is still accepted for backwards compatibility and always wins.
- Import works without a token: importing never plans a replacement, and the first create after a future replacement names its own fresh token.
- Idempotency holds within one apply and for every later apply that starts from saved state. Terraform discards provider private state when an apply fails before state is written, so a retry then generates a new token and a new idempotency key. A lease may already exist under the failed key: the error names the key, and the dashboard or CLI (or a lease list) shows whether it was created. Set an explicit `creation_token` to make a retry after a failed apply replay the same request.
- A pinned `creation_token` assumes that one token names one lease. A forced replacement (`terraform apply -replace=…`, `terraform taint`, or a change to any create-only attribute) keeps the same token, so the next create can find the lease that token already names and replay it instead of creating a new one. Whatever the replacement order, the replay returns the lease being replaced, not a new server. With `create_before_destroy`, the apply then destroys the deposed instance, which deletes that same lease, and still succeeds: state records a `running` lease that no longer exists, and the next plan creates a new one. If you expect to replace leases, leave `creation_token` unset and let the provider generate it; if you pin one, change its value whenever you force a replacement (a new suffix such as `lease-2026-01-rebuild` is enough). A replacement driven by a changed attribute on an unpinned token handles this itself, because the generated token is discarded with the old state.

## Example usage: several leases with `for_each`

```hcl
resource "poolfuse_byok_lease" "build" {
  for_each    = var.builds
  cloud       = "hetzner"
  name        = "build-${each.key}"
  server_type = "cx23"
  image       = "ubuntu-24.04"
  location    = "fsn1"
  ssh_keys    = [var.ssh_public_key]
  ttl         = "2h"
  max_usd     = "0.20"
}
```

## Schema

### Required

- One of `credential_id`, `cloud` or `pool` to name the BYOC connection.
- `plan_id` (or one of `server_type`, `size`, `plan`), `image_id` (or `image`), and `region` (or `location`).
- `ttl_seconds` (Number) or `ttl` (String). Lifetime between 300 and 2592000 seconds (5 minutes to 30 days). The connected relay must accept the value and advertise a high enough maximum.
- `ssh_public_keys` (List of String) or `ssh_keys` (List of String), or `password` (String, Sensitive). Provide exactly one kind when creating a lease. Supply 1–10 SSH public keys or a 24-character password using letters, digits, or `!@#$%^&*`. Passwords are stored in Terraform state when configured. Removing `password` from an existing lease's configuration keeps the recorded value, because the API installs it only at creation; changing it to another value replaces the lease. A later replacement still needs initial access in the configuration, even when the recorded password is kept: the replacement creates a new server.

### Optional

- `creation_token` (String). Optional override; the provider generates and stores one in private state when omitted. Use 8–128 letters, digits, or `. _ : -`.
- `max_usd` (String). Per-lease ceiling in USD for the requested lifetime, using whole billing hours at the compute tariff. Optional and computed: omit it to use the key's enforced budget, and the provider records the ceiling the API enforced in this attribute, so the next plan is empty. A key without a budget requires this value. Supply a decimal string with up to 10 whole digits and at most 6 decimal places: the API stores the amount at micro-dollar precision (6 decimal places) and drops any finer digits, so the provider rejects an amount with more than 6 decimal places. A configured amount is recorded exactly as written, even when the API accepts a lower ceiling: the API enforces the smallest of the requested amount, the key's remaining budget and the pool's remaining budget. Removing it from an existing lease's configuration keeps the recorded value, because the API accepts `max_usd` only at creation. The API stores the accepted amount as a canonical decimal, and the provider compares amounts as decimals, so `"1"`, `"1.0"` and `"1.00"` are the same ceiling: the plan shows one in-place update that records the spelling you wrote (nothing is sent to your cloud account), and the next plan is empty. A genuinely different amount replaces the lease, because the ceiling is fixed at create: the plan says **forces replacement**, and the apply destroys the lease and creates the next one with the configured amount. An amount Terraform can only learn during apply (for example `${other_resource.budget}.00`) replaces the lease too, and the plan says **forces replacement** with `(known after apply)`: the ceiling cannot be compared before the value exists, and an in-place update it cannot perform would misreport the plan.
- `hostname` (String). Hostname with 3–63 characters: lowercase letters, digits and hyphens only (no dots). The first and last characters must be alphanumeric. The provider generates one when omitted.
- `user_data` (String). Cloud-init user data, up to 65536 UTF-8 bytes and subject to the provider limit. Applied once at creation; the read API does not return it.
- `labels` (Map of String). At most 10 labels. Keys use lowercase letters, digits, underscores or hyphens, start with a letter or digit, and cannot start with `mcbp`. Values use at most 63 lowercase letters, digits, underscores or hyphens. Applied once at creation.
- `cloud`, `pool` (String). Connection selectors described above.

### Read-only

- `id` and `server_id` (String). Lease and associated server IDs.
- `credential_id`, `provider_key` and `state` (String). The resolved connection, upstream provider and lease lifecycle state.
- `ipv4` and `ipv6` (String). Server addresses, when available.
- `expires_at` (String). Expiration timestamp in RFC 3339 format.
- `plan_slug` and `image_slug` (String). Human-readable catalog slugs for the resolved native plan and image IDs, when the catalog still has the row.
- `absence_confirmed` (Boolean). Whether the upstream provider confirmed the server is absent.
- `hourly_usd`, `reserved_usd`, and `consumed_usd` (String). Hourly tariff, reserved compute amount, and settled consumption in USD as decimal strings. Consumption is null until reported.

Configuration changes replace the lease, `max_usd` included; a replacement is shown as **forces replacement** in the plan. Destroy requests deletion and waits for both the `deleted` state and confirmation of upstream server absence; a lease that is already `failed` is treated as terminal.

Once the API accepts a creation, the lease is recorded in state before the provider waits for `running`. If that wait cannot confirm readiness, apply succeeds with a warning and the next plan refreshes the lease, so a poll failure never creates a second billable lease. If the API refuses a creation because the idempotency key was reused with a different payload, the provider names that reason; when `creation_token` was generated rather than pinned, the next apply names a fresh token.

A lease in `overdue` or `needs_attention` produces a warning on `state`: the relay has halted it, so check the server in your provider account and contact PoolFuse support before destroying or re-creating it.

A lease in `failed` is only removed from state when the API records no provider server for it. A failed lease that still records a `server_id` keeps its state, warns with that id, and fails `destroy`: the API does not require confirmed absence for `failed`, so the server may still exist. Check it in your provider console and contact PoolFuse support.

If the API returns 404 for a lease that was `running`, `provisioning`, `deleting`, `overdue`, `failed` or `needs_attention` in state, the resource is kept and an error explains key lineage: an own-scope API key only sees leases it created, so a rotated key makes live leases invisible. Keep the state and check `api_key_id` (or the dashboard); only a lease marked `deleted` with provider-confirmed absence is removed on 404. A `deleted` lease whose absence is not confirmed still owns relay cleanup, so it is kept and `destroy` fails until the provider confirmation arrives.

That error blocks every plan in the state file until it is resolved. If the old key cannot be restored, `terraform state rm poolfuse_byok_lease.<name>` removes it from state; the lease keeps running to its TTL and must be cleaned up in the dashboard.

## Import

```sh
terraform import poolfuse_byok_lease.build LEASE_ID
tofu import poolfuse_byok_lease.build LEASE_ID
```

Import needs only the lease ID. `creation_token` stays empty (import never backfills a generated token), and the next create names its own token.

Terraform reads the lease right after the import. The read API returns `credential_id`, `plan_id`, `plan_slug`, `image_id`, `image_slug`, `region`, `labels`, `ttl_seconds` (the distance between `createdAt` and `expiresAt`), `max_usd` (the accepted reservation ceiling), and every read-only attribute, so a configuration that names those values plans without a replacement.

Two create-only values behave differently:

- **`max_usd` is compared as a decimal, not as text.** The API returns the accepted amount as a canonical decimal (`"1"`), while the configuration may spell the same amount another way (`"1.00"`). The first plan after import shows an in-place update that records the configured spelling; nothing is sent to your cloud account. A genuinely different amount replaces the lease with **forces replacement**, because the ceiling is accepted only at creation. Leave `max_usd` out of the configuration entirely and the imported ceiling stays recorded, because a computed value is not removed by omission; the plan stays empty. Amounts with more than 6 decimal places are the one spelling that is not equal: the API keeps micro-dollar precision and the imported lease records the truncated value, so the provider rejects a finer amount rather than plan a replacement that changes nothing billable. Use at most 6 decimal places.
- **`ssh_public_keys`/`ssh_keys` and `password` are adopted.** Create requires exactly one of them, so a lease with no access recorded was imported. The first apply records the configured keys or password in state and does not replace the lease: the API installed them at creation and never returns them, so Terraform cannot compare them. Once recorded, changing them replaces the lease; removing them from the configuration keeps the recorded value.

These attributes still plan a replacement after import, because the read API does not return them and there is no way to prove the configuration matches what the server was created with:

| Attribute | Why |
| --- | --- |
| `hostname`, `name` | The read API does not return the hostname, and the provider generates one when the create omitted it. Leave both out of the configuration to import cleanly. |
| `user_data` | Cloud-init runs once at creation and is not returned. Leave it out of the configuration. |
| `cloud`, `pool` | Configuration-only selectors for `credential_id`, which the read API does return. Use `credential_id` on an imported lease. |
| `server_type`, `size`, `plan`, `image`, `location`, `ttl` | Native spellings of `plan_id`, `image_id`, `region` and `ttl_seconds`. The read API returns the canonical attribute, not the alias, so use the canonical spelling: a configuration that sets only the alias replaces the lease. |

A `404` during the import fails it with an explicit "Could not import" error: an own-scope API key only sees the leases it created, so a lease that is invisible to the configured key cannot be imported (and is probably still running). Import it with the key that created it, or read the ID from the dashboard.

A `404` during a later refresh removes a lease from state only when it is the typed resource-not-found envelope and the lease is already finished (confirmed `deleted`, or `failed` with no provider server). For a lease last seen live the envelope is reported with an API-key lineage error, and any other `404` (a proxy HTML page or the router's "Route not found") is a plain read error; both keep the lease in state.
