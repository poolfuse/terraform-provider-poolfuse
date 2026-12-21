---
page_title: "poolfuse_locations Data Source"
description: |-
  Discover canonical PoolFuse locations.
---

# poolfuse_locations (Data Source)

```terraform
data "poolfuse_locations" "us" {
  country_code = "US"
}
```

## Schema

### Optional

- `zone` (String) Network zone.
- `country_code` (String) Country code.
- `search` (String) Search text.

### Read-only

- `id` (String) Catalog query identifier.
- `locations` (List of Object) Matching locations from all result pages. Each includes `canonical_code`, `name`, `zone`, `country_code`, `city`, `latitude`, `longitude` and `provider_count`.
