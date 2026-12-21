---
page_title: "poolfuse_plans Data Source"
description: |-
  Discover PoolFuse server plans and placement availability.
---

# poolfuse_plans (Data Source)

```terraform
data "poolfuse_plans" "selected" {
  provider_key  = "digitalocean"
  location      = "global:US:new-york"
  min_cpu       = 1
  min_memory_mb = 1024
}
```

Catalog prices are indicative. The server resource requests exact commercial terms for its selected placement.

## Schema

### Optional

- `provider_key` (String) Upstream provider key.
- `location` (String) Canonical location code.
- `region` (String) Upstream region.
- `zone` (String) Network zone.
- `country_code` (String) Country code.
- `city` (String) City.
- `min_cpu` (Number) Minimum CPU cores.
- `min_memory_mb` (Number) Minimum memory in MB.

### Read-only

- `id` (String) Catalog query identifier.
- `plans` (List of Object) Matching plans from all result pages. Each includes `plan`, `provider_key`, `name`, `cpu_cores`, `memory_mb`, `storage_gb`, `bandwidth_gb`, `hourly_price_micros`, `currency`, `architecture` and `locations`.
- `plans.locations` (List of Object) Each location includes `canonical_code`, `location_id`, `available`, `image_codes`, `hourly_price_micros`, `included_traffic_bytes`, `minimum_billed_hours` and `minimum_charge_micros`.

Price and charge values are in millionths of the corresponding plan currency.
