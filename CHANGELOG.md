# Changelog

## 0.1.1 (Unreleased)

- Close `P-HIGH-87a..e` pre-launch fixes:
  - Clear private-state `creation_token` on replacement plans (including `-replace` with unchanged inputs) so replacements never reuse a deposed resource's idempotency token.
  - Mark `GetSSHKey` synthetic 404 with `NotFound: true` so vanished SSH keys leave state cleanly on refresh and destroy.
  - Require a valid UUID `hetzner_marker` when creating a Hetzner `customer_relay` connection (`poolfuse_byok_credential`).
  - Pass a per-attempt nonce on `poolfuse_byok_server` label retries so a 409 transition conflict is not replayed from the 24-hour idempotency cache, and clear auto-generated `creation_token` on definitive 4xx errors on `poolfuse_server`.
  - Mark `poolfuse_server.ssh_key_ids` as `Required` (1 to 10 keys) to match `POST /v1/resources`; confirm `poolfuse_byok_lease` `ImportState` support.
- Raise maximum lease TTL from `604800` seconds (7 days) to `2592000` seconds (30 days / `720h`).

## 0.2.0 (Unreleased)

- Rename the provider and its registry namespace to `PoolFuse` (DECISIONS.md §0): the provider type is `poolfuse`, the source address is `poolfuse/poolfuse`, the release binary is `terraform-provider-poolfuse`, and the Go module is `github.com/poolfuse/terraform-provider-poolfuse`. PoolFuse is a product of MonoVPS, LLC.
- Rename every resource and data source to `poolfuse_*`. The pre-rename `monovps_*` type names stay registered as aliases of the same schema, so existing state and HCL keep working; see the migration note below.
- Default API origin is now `https://api.poolfuse.com`.
- Read `POOLFUSE_API_URL`, `POOLFUSE_API_KEY_ID` and `POOLFUSE_API_SECRET` first, with a silent fallback to the pre-rename `MONOVPS_API_URL`, `MONOVPS_API_KEY_ID` and `MONOVPS_API_SECRET`. The live-test gate reads `POOLFUSE_LIVE` with the same fallback to `MONOVPS_LIVE`.
- Diagnostics, schema descriptions and docs name PoolFuse. Wire protocol, request signing and ownership markers are unchanged, so the provider talks to the same control plane.

### Migrating from `monovps_*`

Upgrading the provider needs no state change: the `monovps_*` addresses keep resolving to the same schema. To adopt the new names, rename the addresses in HCL and move the corresponding state entries:

```sh
terraform state mv monovps_server.web poolfuse_server.web
terraform state mv monovps_byok_lease.build poolfuse_byok_lease.build
```

Repeat per resource and data source (data sources keep no state, so only the HCL changes).
- Reject a `poolfuse_byok_lease` `max_usd` with more than 6 decimal places. The API stores the ceiling as micro-dollars and drops finer digits, so a finer amount was recorded as written and an imported lease recorded the truncated value, which then planned a replacement for a difference that bills nothing. Use at most 6 decimal places.
- Normalise the Coder templates' lease hostname for every workspace name, not only underscores: any character outside lowercase letters, digits and hyphens becomes a hyphen, leading and trailing hyphens are trimmed, a name shorter than three characters gets a `ws-` prefix, a name with no usable characters becomes `workspace`, and the result is capped at the provider's 63-character maximum without ending in a hyphen. Dotted, padded and one-character workspace names previously failed the hostname validator at plan time.
- Document that switching a lease between `ssh_keys` and `ssh_public_keys` replaces it even for an identical key, that a pinned `creation_token` replays the lease it already names when a replacement is forced, so leave it unset if you plan to replace leases, and that `max_usd` keeps 6 decimal places.

## 0.1.0 (Unreleased)

- Add protocol v6 support for Terraform and OpenTofu.
- Manage servers with commercial quote approval, idempotent provisioning, label updates, import and provider-confirmed deletion.
- Register and import SSH keys.
- Browse plans, locations and images, and read servers by ID.
- Provision in a customer cloud account (BYOC) through a non-custodial relay or the encrypted vault.
- Create expiring BYOC leases with a 300–604800 second TTL and an optional per-lease USD ceiling.
- Generate the `creation_token` automatically and keep it in Terraform private state, so it is never required in HCL; an explicit token is still accepted for backwards compatibility. Leases walk deterministic generations, so an expired or destroyed lease is recreated without a new token while confirmed terminal generations are never reused. Import works without a token.
- Resolve the BYOC connection from `cloud = "<provider>"` (the account's only validated connection for that cloud) or `pool = "<connection label>"` alongside an optional `credential_id`; an ambiguous match fails the plan with the candidate list instead of picking one silently.
- Accept `hcloud_server` / `digitalocean_droplet` attribute aliases on `poolfuse_byok_lease` (`name`, `server_type`/`size`/`plan`, `image`, `location`/`region`, `ssh_keys`) plus `user_data`, `labels`, `max_usd` and `ttl`, with native plan and image slugs passed through unchanged. Conflicting aliases fail at plan time.
- Remove a managed server from state only for a typed resource-not-found envelope (HTTP 404, JSON, `not_found` with a resource detail); a proxy HTML 404 or the router's "Route not found" answer is an error and keeps state, for managed servers, BYOC servers and leases alike.
- Keep an accepted BYOC server or lease in state when the readiness wait cannot confirm it; apply warns instead of tainting the resource, so the next plan refreshes it rather than creating a second billable resource.
- Explain the control plane's idempotency payload-mismatch 409 and clear an auto-generated `creation_token` (or point at the pinned one) so the next apply can recover.
- Report a `key_policy_approval_pending` create as an approval request with its dashboard URL, not as an unknown outcome.
- Update `poolfuse_byok_server` labels in place instead of replacing the server, and read them back.
- Expose `plan_slug`/`image_slug` on `poolfuse_byok_lease` and warn on `overdue` and `needs_attention` leases.
- Treat a `failed` BYOC lease as absent only when the API records no provider server; otherwise keep state and name the server.
- Keep a BYOC lease in state when a 404 arrives for a lease last seen live, which is usually a rotated own-scope API key.
- Warn when a managed server is removed from state on a 404 that may be a different tenant.
- Converge `labels = {}` and retry a label update while a server is applying a transition.
- Adopt a matching SSH key without destroying it: record its registered name, refuse a conflicting name, and never replace an adopted key because of a rename.
- Add an optional `creation_token` to `poolfuse_byok_credential`: with a token a crash retry replays the create, without one a duplicate fails loudly with the import command, and there is no rotation ceiling.
- Keep a BYOC lease in state when a 404 arrives for a lease last seen `failed`, `needs_attention` or `deleted` without confirmed absence, and document `terraform state rm` as the way out.
- Refuse more than ten `poolfuse_byok_server` labels at plan time.
- Import `poolfuse_byok_credential` resources, with the identity recovered from the read API and the create-only secrets left unset.
- Refuse a `creation_token` shared by two credential blocks in one apply, and warn when creating a token that finds a connection which already existed.
- Import `poolfuse_byok_lease` resources by lease ID. The read API returns the resolved connection, plan, image, region, lifetime, labels and the reservation ceiling, so a configuration that names the native IDs plans cleanly after import; `max_usd` is compared as a decimal, so `"1"` and `"1.00"` never replace the lease, and the create-only SSH keys or password are adopted into state on the first apply. `hostname`/`name`, `user_data`, the `cloud`/`pool` selectors and the native aliases still replace, because the read API cannot return them. An import of a lease the configured key cannot see fails with an explicit error instead of adopting an empty resource. Previously the documentation promised import while the resource did not implement it, and a realistic configuration planned a destroy-and-create of a running lease.
- Make `max_usd` optional and computed on `poolfuse_byok_lease`. A create that omits it now records the ceiling the API enforced, instead of failing with "Provider produced inconsistent result after apply" and leaving the lease tainted for a destroy-and-recreate, and the plan after that apply is empty. A configuration that omits `max_usd` after an import keeps the recorded ceiling instead of planning a replacement.
- Add offline `*.tftest.hcl` suites for Terraform and OpenTofu (`tests/` and the two Coder templates), run by `scripts/tftest.sh` with both CLIs and no credentials. They pin the drop-in lease shape, native attribute aliases and slugs, the `ttl` duration window (300–604800 seconds), the `max_usd` decimal ceiling, `creation_token` optionality, and both templates' TTL/USD defaults.
- Add the `devbox-linux` and `agent-workspace` Coder templates under `examples/coder/`, in the coder/registry contribution format, with mocked-provider tests. Both create a BYOC lease, so the workspace server runs in the customer's own cloud account.
- Prove the mirror guard in `scripts/tftest.sh`: the guard now lives in `scripts/tftest-mirror.sh`, and `scripts/tftest-guard.test.sh` (run in the `tftest` CI job) asserts it refuses an empty path, `/`, `$HOME`, a non-mirror directory inside the repository and a mirror outside it, and deletes an in-repository mirror.
- Require a lease plan, image and location at plan time again: `plan_id`, `image_id` and `region` are Optional+Computed, so the check reads the configuration, where an omitted value is null, instead of the plan, where it is unknown.
- Plan a replacement for a changed `poolfuse_byok_lease` `max_usd`, including an amount Terraform only learns during apply, so the plan never claims an in-place update the apply cannot perform: the ceiling is accepted only at creation, and an unknown amount now plans "forces replacement" the way any other unknown create-only value does. A known different amount replaces the lease in one honest plan-then-apply instead of being planned in place and refused; an amount Terraform only learns during apply (for example `${terraform_data.budget.output}.00`) no longer fails with "Provider produced inconsistent final plan" or with a refusal, because the replacement's create records the value once the dependency has produced it. A decimal-equal amount stays an in-place update that records the configured spelling, and omitting `max_usd` keeps the recorded ceiling. `Update` still refuses a different ceiling with both amounts if a plan ever reaches it, but no plan does.
- Send only the configured `max_usd` on a lease create, so the second half of a replacement no longer bills the ceiling recorded for the lease it replaced. A replacement create without `max_usd` omits the field and records the ceiling the API enforces, as a first create does.
- Keep an existing lease when `password` is removed from the configuration, matching `ssh_public_keys`: the API installs the initial access only at creation, so the recorded value stays and only a genuinely different password replaces the lease.
- A create-shaped plan leaves `creation_token` unknown even when a token is stored, so replacing a lease no longer fails with "Provider produced inconsistent final plan: .creation_token was known, but now unknown"; `Create` still reuses the stored token, so a retried create stays idempotent within one apply and after state has been saved.
- Explain an unconfirmed lease create instead of only reporting "outcome unknown": the diagnostic names the idempotency key, says a lease may already exist under it, says to check the PoolFuse dashboard or CLI (or list leases) before applying again, and says an explicit `creation_token` makes re-applies idempotent across failed applies. Terraform discards provider private state when an apply fails, so a retry after that starts a new token and a new key.
- Name the replacement in the initial-access diagnostic: a create-shaped plan (a first create or the create half of a replacement) with no access configured now says that this change creates a new server (replacement) and needs exactly one of `ssh_public_keys`/`ssh_keys` or `password`. Removing `password` from a lease keeps the recorded value, but a later replacement needs access in the configuration again.
- Document that a configured `max_usd` is recorded as written even when the API accepts a lower ceiling (it enforces the smallest of the requested amount, the key's remaining budget and the pool's remaining budget), that removing `max_usd` from an existing lease's configuration keeps the recorded value, and that a genuinely different amount replaces the lease, shown as "forces replacement" in the plan, because it is fixed at create.
