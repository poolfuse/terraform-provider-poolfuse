---
page_title: "PoolFuse Provider"
description: |-
  Manage PoolFuse servers, SSH keys, and BYOC resources using Terraform or OpenTofu.
---

# PoolFuse Provider

Use the provider to provision servers from commercial quotes, manage SSH keys, and query the catalog. To provision in your own cloud account, use a BYOC connection with `poolfuse_byok_server` or `poolfuse_byok_lease`.

## Example usage

```terraform
terraform {
  required_providers {
    poolfuse = {
      source = "poolfuse/poolfuse"
    }
  }
}

provider "poolfuse" {}
```

## Schema

### Optional

- `api_url` (String) API origin. Defaults to `POOLFUSE_API_URL` or `https://api.poolfuse.com`. Use HTTPS for remote origins.
- `api_key_id` (String) Tenant API credential ID. Defaults to `POOLFUSE_API_KEY_ID`.
- `api_secret` (String, Sensitive) Tenant API credential secret. Defaults to `POOLFUSE_API_SECRET`.

Supply both credential values. A read key is sufficient for catalog and quote requests, resource reads and planning. Use a manage key to apply writes.
