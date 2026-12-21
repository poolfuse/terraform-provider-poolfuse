# PoolFuse Coder templates

Two [Coder](https://coder.com) templates that provision a workspace on a PoolFuse BYOC lease:

| Template | Use case | Default plan | Default TTL | Default `max_usd` |
| --- | --- | --- | --- | --- |
| [`devbox-linux`](devbox-linux/) | A developer machine with devbox, direnv and code-server | `cpx22` | `8h` | `2.00` |
| [`agent-workspace`](agent-workspace/) | A memory-heavier machine for coding agents, with Node and a persistent tmux session | `cpx31` | `4h` | `3.00` |

**BYOC:** the workspace server runs in the customer's own cloud account, through a PoolFuse BYOC connection. PoolFuse orchestrates the lease, records its lifetime and closes it when the TTL runs out or the workspace is deleted. The compute is billed by the customer's cloud provider, not by PoolFuse.

## Push a template

```sh
export POOLFUSE_API_KEY_ID=...
export POOLFUSE_API_SECRET=...
coder login https://coder.example.com
coder templates push poolfuse-devbox --directory examples/coder/devbox-linux
coder templates push poolfuse-agent --directory examples/coder/agent-workspace
```

The provisioner needs the PoolFuse credential in its environment. Set `poolfuse_credential_id` per template when the account has more than one validated connection for the cloud; the templates otherwise use the account's only validated connection for `poolfuse_cloud`.

## Offline tests

Each template carries a `*.tftest.hcl` suite that mocks the Coder provider and the PoolFuse provider, so `terraform test` and `tofu test` need no Coder deployment, no PoolFuse credential, no cloud account and no network:

```sh
terraform init
terraform test
```

From the repository root, `scripts/tftest.sh` runs these suites together with the provider suites in `tests/`.

## Submitting to `coder/registry`

These directories follow the [coder/registry contribution format](https://github.com/coder/registry/blob/main/CONTRIBUTING.md): a `main.tf`, a `README.md` with the required frontmatter (`display_name`, `description`, `icon`, `verified`, `tags`), exactly one `h1`, and `tf` code fences. To submit them:

1. Fork `coder/registry` and create the namespace `registry/poolfuse/` with an `avatar.svg` or `avatar.png` in `registry/poolfuse/.images/` and a namespace `README.md`.
2. Copy each directory to `registry/poolfuse/templates/<template-name>/`. The `icon` frontmatter path (`../../../../.icons/...`) resolves from that location.
3. Run `terraform init && terraform test` inside each copied directory.
4. Open a PR against `coder/registry` describing both templates and the BYOC custody model: the machine runs in the customer's own cloud account and PoolFuse never hosts it.

Templates are optional in `coder/registry` (modules require tests, templates do not), but both templates here ship an offline suite because an untested lease default is a billing bug.
