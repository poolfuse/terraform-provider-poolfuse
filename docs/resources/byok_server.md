---
page_title: "poolfuse_byok_server Resource"
description: |-
  Provision and manage a server in a customer cloud provider account.
---

# poolfuse_byok_server

Create a server using a verified BYOC connection. The provider waits for the server to run before completing creation. If you configure `desired_power = "stopped"`, it then stops the server. The upstream provider handles billing.

## Example usage

```hcl
resource "poolfuse_byok_server" "worker" {
  credential_id   = var.credential_id
  hostname        = "build-worker"
  region          = "fsn1"
  plan_id         = "cx23"
  image_id        = "ubuntu-24.04"
  ssh_public_keys = [var.ssh_public_key]
  labels          = { environment = "development" }
  desired_power   = "running"
}
```

### Connection selection

Set `credential_id`, or set `cloud`/`pool` and let the provider resolve one of the account's validated connections:

```hcl
resource "poolfuse_byok_server" "worker" {
  cloud           = "hetzner"   # the account's only validated Hetzner connection
  hostname        = "build-worker"
  region          = "fsn1"
  plan_id         = "cx23"
  image_id        = "ubuntu-24.04"
  ssh_public_keys = [var.ssh_public_key]
}
```

`pool` matches a connection label, optionally narrowed by `cloud`. If more than one connection matches, the plan fails and lists them; the provider never picks one silently. A connection created by `poolfuse_byok_credential` in the same apply is resolved during apply.

## Schema

### Required

- One of `credential_id`, `cloud` or `pool` to name the BYOC connection.
- `hostname` (String). Hostname with 3–63 characters: lowercase letters, digits and hyphens only (no dots). The first and last characters must be alphanumeric.
- `region`, `plan_id`, and `image_id` (String). Region, plan, and image identifiers accepted by the upstream placement.
- `ssh_public_keys` (List of String) or `password` (String, Sensitive). Provide exactly one when creating a server. Supply 1–10 SSH public keys or a 24-character password using letters, digits, or `!@#$%^&*`. Passwords are stored in Terraform state when configured.

### Optional

- `creation_token` (String). Optional override. The provider generates one for every server and keeps it in Terraform private state, so it never has to be written in HCL. When set, use 8–128 letters, digits, or `. _ : -` and keep it unchanged across retries. A replace with changed create inputs names a fresh token automatically.
- `cloud` (String). Provider key whose only validated connection is used, for example `"hetzner"` or `"digitalocean"`. Several matching connections fail the plan; the provider never picks one silently.
- `pool` (String). Label of the connection to use, optionally narrowed by `cloud`. Several matches fail the plan.
- `labels` (Map of String). Server labels, read back from the API. Changing them updates the server in place (`POST /v1/byok/servers/{id}/labels`); it never recreates a running server. The API refuses a label update while the server is applying a transition. An empty map removes all labels; omitting the attribute leaves labels unmanaged.
- `volume_ids` (List of String). Up to seven volume IDs to attach at creation.
- `desired_power` (String). `running` or `stopped`. Defaults to `running`.

The token is never required in HCL. Terraform has no durable storage for a value before a resource exists, so if an apply fails before any state is written, the next apply starts a new token; check the provider console for a server from the failed attempt before retrying.

### Read-only

- `id` (String). BYOC server ID.
- `phase` (String). Current lifecycle phase.
- `provider_instance_id` (String). Upstream instance ID.
- `ipv4` and `ipv6` (String). Server addresses, when available.
- `created_at` (Number). API Unix timestamp for server creation.

A create that needs account-owner approval returns HTTP 202 with an approval URL and creates nothing. Terraform reports the URL as an error: approve it in the dashboard and apply the same plan again. The approval is bound to the request key and body digest, so a changed plan needs a new approval, and an unused approval expires after 30 minutes.

A label update is refused with 409 while the server is applying a transition. The provider retries for up to 60 seconds, then reports that the server was still applying and asks you to re-run apply; `desired_power` changes wait for the same next apply.

Changes to `labels` are applied in place. Changes to `desired_power` start or stop the existing server. Changes to other creation settings require replacement and name a fresh token automatically.

A forced replacement with unchanged create inputs (a tainted resource or `-replace`) reuses the stored token, which the API answers by replaying the server being replaced. Set a fresh `creation_token` when forcing a replacement that way.

Once the API accepts a creation, the server is recorded in state before the provider waits for it to run. If that wait cannot confirm the state, apply succeeds with a warning and the next plan refreshes the server, so a poll failure never creates a second billable server. If the API refuses a creation because the idempotency key was reused with a different payload, the provider names that reason; when `creation_token` was generated rather than pinned, the next apply names a fresh token.

A read `404` removes the server from state only when it is the API's typed resource-not-found envelope. A proxy HTML `404` or the router's "Route not found" answer is an error and keeps the server in state.

## Import

```sh
terraform import poolfuse_byok_server.worker "$BYOC_SERVER_ID"
```

Use the BYOC server ID. Configure the imported placement and desired power in HCL. Omit `creation_token`, `ssh_public_keys`, `password`, and `volume_ids` from the initial import configuration because the read API omits these creation settings; `labels` is read back by the API.
