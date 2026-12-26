---
page_title: "poolfuse_byok_credential Resource"
description: |-
  Connect a customer cloud provider account to PoolFuse.
---

# poolfuse_byok_credential

A BYOC connection lets PoolFuse provision infrastructure in your cloud account. Use `customer_relay` with a non-custodial relay on Hetzner or DigitalOcean, or `custodial` to submit credentials to the PoolFuse vault. Upstream compute is billed by the upstream provider.

## Example usage

```hcl
resource "poolfuse_byok_credential" "hetzner" {
  kind           = "customer_relay"
  provider_key   = "hetzner"
  label          = "Hetzner relay"
  relay_url      = var.relay_url
  relay_key_id   = var.relay_key_id
  hetzner_marker = var.hetzner_marker
}

resource "poolfuse_byok_credential" "linode" {
  kind            = "custodial"
  provider_key    = "linode"
  label           = "Linode account"
  credential_json = jsonencode({ token = var.linode_token })
}
```

## Schema

### Required

- `kind` (String). Either `customer_relay` or `custodial`.
- `provider_key` (String). The upstream provider. Custodial connections accept the provider keys in the API's enum, for example `digitalocean`, `hetzner`, `linode`, `upcloud` or `openstack`. A relay connection uses `hetzner` or `digitalocean`.
- `label` (String). The connection label, up to 64 characters.

### Connection settings

- `relay_url` (String). Required for `customer_relay`. HTTPS origin of your non-custodial relay, such as a `workers.dev` URL or your own relay hostname.
- `relay_key_id` (String). Required for `customer_relay`. The relay's 64-character lowercase hexadecimal key ID.
- `hetzner_marker` (String). Required for a Hetzner `customer_relay` connection; UUID of the Hetzner provider identity marker. Forbidden for other providers.
- `config_json` (String, Sensitive). Optional provider-specific JSON object for custodial connections. Defaults to `{}`.
- `credential_json` (String, Sensitive). Required provider-specific JSON object for custodial connections. Use a sensitive input variable and restrict access to Terraform state.
- `validate` (Boolean). Defaults to `true`. Validates custodial credentials on creation or when enabled on an existing resource. Validation checks provider account identity.

### Read-only

- `id` (String). Connection ID used by BYOC resources and placement searches.
- `status` (String). Validation status.
- `created_at` and `validated_at` (Number). API Unix timestamps. `validated_at` is null until validation completes.

`creation_token` (String, optional) names the create. With a token, the idempotency key is derived from the token, `provider_key` and `label` only, never from `config_json` or `credential_json`, so a crash after the API committed replays the same request instead of creating a duplicate. Without a token, each create uses a fresh key: a crash retry fails loudly with `provider_account_already_connected` rather than sharing a row by accident, and destroy followed by create always works.

Give a replacement a new `creation_token`. Every connection setting is replace-only, so rotating `credential_json` destroys and re-creates the connection; with the old token the API answers `Connection key already used`, because it keeps the deleted row's key. Changing the token is the supported way to rotate, and there is no limit on how often.

One `creation_token` per credential block. Terraform creates resources in parallel, so two blocks sharing a token are refused before either reaches the API: a shared token would make both state entries adopt one connection. For `for_each` or modules, combine a base value with the instance key: `creation_token = "${var.token}-${each.key}"`.

A create that finds an existing connection is never adopted silently. With a token, the provider lists the tenant's live connections before creating and warns when the returned id was already there, which means another configuration or an interrupted apply owns it; if the list cannot be read, it warns that adoption could not be checked. Without a token each create is a fresh id, so a duplicate fails loudly with `provider_account_already_connected`, whose message names both ways out: import the existing connection, or delete the unused connection in the dashboard. The id quoted there is matched by provider key and label only, because the API does not say which provider account a connection belongs to, so confirm it is the account this configuration names before importing.

## Import

```sh
terraform import poolfuse_byok_credential.prod CONNECTION_ID
tofu import poolfuse_byok_credential.prod CONNECTION_ID
```

The read API returns the id, provider key, label, kind, status and timestamps, and import recovers those. It never returns `relay_url`, `relay_key_id`, `config_json`, `credential_json` or `creation_token`, so an imported connection is configured with the identity only, exactly as in the example above:

```hcl
resource "poolfuse_byok_credential" "prod" {
  provider_key = "hetzner"
  label        = "prod"
  kind         = "customer_relay"
  validate     = false
}
```

That plan is empty: those attributes are absent from both state and configuration, and the secrets are already stored server-side. Setting any of them afterwards plans a replacement (all connection settings are replace-only). Do not apply that replacement for an imported connection unless you intend to create a new one; the old connection would be deleted.

Changes to connection settings require replacement, except for `validate`. Destroy removes the connection and erases its stored payload. Revoke the upstream provider key through your cloud account when required.
