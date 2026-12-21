---
page_title: "poolfuse_images Data Source"
description: |-
  Discover canonical PoolFuse server images.
---

# poolfuse_images (Data Source)

```terraform
data "poolfuse_images" "ubuntu" {
  provider_key = "digitalocean"
  type         = "os"
  distribution = "ubuntu"
}
```

## Schema

### Optional

- `provider_key` (String) Upstream provider key.
- `edition` (String) Image edition.
- `type` (String) Image type, `os` or `app`.
- `distribution` (String) Operating system distribution.
- `architecture` (String) CPU architecture.
- `search` (String) Search text.

### Read-only

- `id` (String) Catalog query identifier.
- `images` (List of Object) Matching images from all result pages. Each includes `canonical_code`, `name`, `type`, `distribution`, `version`, `architecture`, `app_name` and `provider_count`.
