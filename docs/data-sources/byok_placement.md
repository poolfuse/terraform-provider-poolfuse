---
page_title: "poolfuse_byok_placement Data Source"
description: |-
  Rank BYOC placements for verified customer provider connections.
---

# poolfuse_byok_placement

Find placements that satisfy your image, location, resource, or price requirements. Search one verified connection with `credential_id`, or search across 2–10 connections with `credential_ids` on the Pro plan.

```hcl
data "poolfuse_byok_placement" "ubuntu" {
  credential_id = var.credential_id
  sort          = "price"

  requirements = {
    image_family   = "ubuntu"
    region         = "eu-central"
    min_vcpus      = 2
    min_memory_mib = 2048
    ipv4_required  = true
  }
}

output "top_placement" {
  value = data.poolfuse_byok_placement.ubuntu.top_match
}
```

## Schema

- `credential_id` (String) or `credential_ids` (List of String). Provide exactly one.
- `sort` (String). `price`, `performance`, or `balanced`. Defaults to `price`.
- `requirements` (Object). Supply `image_family` (String). Optional filters are `architecture`, `city`, `cpu_tiers`, `disk_type`, `ipv4_required`, `max_hourly_price_micros`, `min_disk_gib`, `min_memory_mib`, `min_vcpus`, `provider_allow`, `provider_deny`, `region`, and `regions`.

### Read-only

- `id` (String). Identifier for this query.
- `top_match` (Object). First ranked placement, or null when there are no candidates.
- `candidates` (List of Object). Placements in ranking order. Each includes `credential_id`, `provider_key`, `plan_provider_id`, `provider_location_id`, `canonical_image_code`, `canonical_location_code`, catalog IDs `plan_id`, `location_id`, and `image_id`, and available region and location names and slugs. The `specs`, `price`, and `performance` objects describe capacity, comparison prices, and benchmark information. Network availability values may be null when unknown.
