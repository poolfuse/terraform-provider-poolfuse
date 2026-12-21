---
page_title: "poolfuse_server Data Source"
description: |-
  Read an existing PoolFuse server by resource ID.
---

# poolfuse_server (Data Source)

```terraform
data "poolfuse_server" "existing" {
  id = var.server_id
}
```

## Schema

### Required

- `id` (String) Server resource ID.

### Read-only

- `provider_key` (String) Upstream provider key.
- `plan` (String) Upstream plan ID.
- `location` (String) Canonical location code.
- `image` (String) Canonical image code.
- `hostname` (String) Server hostname.
- `status` (String) Current lifecycle phase.
- `power_state` (String) Reported power state when supplied.
- `ipv4` (String) IPv4 address, preferring the primary address.
- `ipv6` (String) IPv6 address, preferring the primary address.
- `labels` (Map of String) Server labels.
- `ssh_key_ids` (Set of String) Registered SSH key IDs used for the server.
