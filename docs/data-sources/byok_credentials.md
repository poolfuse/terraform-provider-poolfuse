---
page_title: "poolfuse_byok_credentials Data Source"
description: |-
  List customer provider connections.
---

# poolfuse_byok_credentials

Returns metadata for the BYOC connections visible to the configured PoolFuse API key.

```hcl
data "poolfuse_byok_credentials" "connections" {}

output "validated_connections" {
  value = {
    for connection in data.poolfuse_byok_credentials.connections.credentials :
    connection.id => connection.label
    if connection.status == "validated"
  }
}
```

## Read-only attributes

- `id` (String). Identifier for this list.
- `credentials` (List of Object). Each entry includes `id`, `provider_key`, `label`, `kind`, and `status` as strings, plus `created_at` and `validated_at` as API Unix timestamps. `validated_at` is null until validation completes.
