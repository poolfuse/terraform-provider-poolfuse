---
page_title: "poolfuse_server Resource"
description: |-
  Provision a PoolFuse server from an explicitly accepted commercial quote.
---

# poolfuse_server (Resource)

Provision and label a PoolFuse server. Placement, hostname and the registered SSH keys are set at creation. Changing them requires replacement. Label changes are applied in place.

## Example usage

```terraform
resource "poolfuse_server" "web" {
  provider_key   = var.provider_key
  plan           = var.plan
  location       = var.location
  image          = var.image
  hostname       = "web-01"
  ssh_key_ids    = [poolfuse_ssh_key.operator.id]
  labels         = { environment = "production" }
  accept_quote   = var.accept_quote
}
```

Plan first with `accept_quote = false` and review the quoted price, traffic terms and policies. Then set it to `true` and review the plan to be applied. For unattended apply, you can pin the previously reviewed `quote_fingerprint` with `expected_quote_fingerprint`. The provider fetches a fresh quote at apply and checks the fingerprint before submitting provisioning. When placement is unknown during planning, the expected fingerprint is required.

The provider generates a `creation_token` and keeps it in Terraform private state, so it never has to be written in HCL. Keep the same creation inputs through an interrupted apply: the provider derives a stable idempotency key, recovers the original receipt through same-key replay and reads the returned server ID. If recovery is inconclusive, use the diagnostic's key to reconcile the request before changing inputs. A replace with changed create inputs names a fresh token automatically.

Destroy waits for provider-confirmed absence. The API can request a separate estimate approval for traffic settlement. To approve, apply `confirm_traffic_settlement_micros` to the existing resource before rerunning destroy. The final traffic reading determines the charge.

## Schema

### Required

- `provider_key` (String) Upstream provider key, as returned by the plans catalog.
- `plan` (String) Upstream plan ID, as returned by the plans catalog.
- `location` (String) Canonical location code.
- `image` (String) Canonical image code or unambiguous distribution-version alias.
- `hostname` (String) Server hostname, 3 to 64 characters.

### Optional

- `ssh_key_ids` (Set of String) Up to 10 registered key IDs. Omit or set an empty set to create without registered keys.
- `labels` (Map of String) Server labels. Omit to leave them unmanaged or use an empty map to clear them.
- `creation_token` (String) Optional override for the generated lowercase UUID v4. Preserved across retries; a create plan never requires it. Import does not backfill one, so the first plan after import is empty.
- A read `404` removes the server only when it is the API's typed resource-not-found envelope; a proxy HTML `404` or the router's "Route not found" answer is an error and keeps the server in state.
- `accept_quote` (Boolean) Must be `true` to create the server at the planned terms.
- `expected_quote_fingerprint` (String) SHA-256 fingerprint from the reviewed quote. Required if placement was unknown at planning.
- `confirm_traffic_settlement_micros` (Number) Explicitly approved traffic settlement estimate in micro-USD.
- `create_timeout_seconds` (Number) Seconds to wait for readiness and initial labeling. Defaults to 600.
- `delete_timeout_seconds` (Number) Seconds to wait for provider-confirmed absence. Defaults to 600.

### Read-only

- `id` (String) Server resource ID.
- `status` (String) Current lifecycle phase.
- `power_state` (String) Power state reported by the API when supplied.
- `ipv4` (String) IPv4 address, preferring the primary address.
- `ipv6` (String) IPv6 address, preferring the primary address.
- `quote_fingerprint` (String) Fingerprint binding the quoted terms to the placement, origin and API key ID.
- `quoted_hourly_price_micros` (Number) Hourly compute price in millionths of `quoted_currency`.
- `quoted_monthly_compute_micros` (Number) Monthly compute maximum when supplied, in millionths of `quoted_currency`. Traffic is separate.
- `quoted_currency` (String) ISO currency code.
- `quoted_traffic_terms_json` (String) JSON with the traffic allowance, proration, overage price and policy options.
- `quoted_traffic_hold_micros` (Number) Wallet hold for traffic, in millionths of `quoted_currency`.
- `quoted_minimum_billed_hours` (Number) Minimum billing hours when supplied.
- `quoted_minimum_charge_micros` (Number) Minimum charge when supplied, in millionths of `quoted_currency`.
- `quoted_terms_version` (String) Quoted terms version.
- `quoted_terms_digest` (String) Quoted terms digest.
- `quoted_terms_url` (String) URL of the quoted terms.
- `quoted_provider_aup_url` (String) URL of the provider acceptable use policy.

## Removal, 404 and approvals

If the API returns 404 for this server in the configured tenant, the resource is removed from state and a warning names the server. That 404 means either the row was purged or `api_key_id` points at a different organization; in the second case the server may still be running and billing there.

A create that needs account-owner approval returns HTTP 202 with an approval URL and creates nothing. Terraform reports the URL as an error; approve it in the dashboard and apply the same plan again. The approval is bound to the request's idempotency key **and** the request body digest, so:

- a re-plan whose quote changed (different commercial terms) produces a different digest and therefore a new approval request, not a resume of the old one;
- an approval expires after 30 minutes;
- a second apply after approval reuses the same idempotency key and creates exactly one server.

## Import

Use the existing server ID and configure its current placement and hostname. Leave `creation_token` and `accept_quote` unset for an existing imported server. The server read API does not include historical quote details, so quote attributes are absent after import.

```sh
terraform import poolfuse_server.web RESOURCE_ID
tofu import poolfuse_server.web RESOURCE_ID
```
