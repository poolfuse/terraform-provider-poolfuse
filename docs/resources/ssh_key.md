---
page_title: "poolfuse_ssh_key Resource"
description: |-
  Register an SSH public key on PoolFuse.
---

# poolfuse_ssh_key (Resource)

Register a public key that can be passed to a server's `ssh_key_ids`. Changing the name or public key replaces the registered key.

If the API already holds this key material (tenant-wide fingerprint uniqueness), the provider does not fail: when the registered name matches `name`, it adopts that row, records it in state, and warns. When the registered name differs, the apply stops with an error naming the registered key, because writing one name to state and another to configuration would plan a replacement and delete a key this configuration does not own. Set `name` to the registered name, or import the key.

An adopted key ignores a later `name` change: the provider keeps the registered name and warns, so a rename can never destroy a key registered elsewhere. Rename it in the dashboard, or remove the resource from state.

This protection needs the `adopted` flag, so it covers keys created by this provider version. State written by an earlier version, and keys brought in with `terraform import`, have no flag: the provider treats them as owned, and a `name` change still plans a replacement. Check `adopted` in state (`terraform state show`) before renaming; the API refuses the delete while an active server references the key, so the destroy fails rather than breaking another workspace.

```terraform
resource "poolfuse_ssh_key" "operator" {
  name       = "operator"
  public_key = file(pathexpand("~/.ssh/id_ed25519.pub"))
}
```

## Schema

### Required

- `name` (String) Name, 1 to 64 characters.
- `public_key` (String) SSH public key in OpenSSH format.

### Read-only

- `id` (String) SSH key ID.
- `fingerprint` (String) Fingerprint reported by the API.
- `adopted` (Boolean) True when the key already existed and this resource adopted it instead of creating it.

## Import

```sh
terraform import poolfuse_ssh_key.operator KEY_ID
tofu import poolfuse_ssh_key.operator KEY_ID
```
