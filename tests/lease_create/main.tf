# Offline lifecycle suite for poolfuse_byok_lease.
#
# Terraform's test framework mocks both sides here: `mock_provider` replaces
# every provider call, so this suite needs no PoolFuse credential, no relay, no
# cloud account and no network. It pins the shape users write: native
# hcloud_server attribute names, native plan/image/location slugs, a duration
# `ttl`, a `max_usd` value that bounds the compute reservation, and no
# `creation_token` in HCL.

terraform {
  required_providers {
    poolfuse = {
      source = "poolfuse/poolfuse"
    }
  }
}

variable "ssh_public_key" {
  type        = string
  description = "Offline fixture key installed on the lease."
}

variable "max_usd" {
  type        = string
  default     = "0.50"
  description = "Bounds the compute reservation for the lease lifetime."
}

resource "poolfuse_byok_lease" "dev" {
  cloud       = "hetzner"
  name        = "offline-devbox"
  server_type = "cpx22"
  image       = "ubuntu-24.04"
  location    = "fsn1"
  ssh_keys    = [var.ssh_public_key]
  user_data   = "#cloud-config\npackages: [git]\n"
  labels      = { environment = "test" }
  ttl         = "3h"
  max_usd     = var.max_usd
}

output "lease_id" {
  value = poolfuse_byok_lease.dev.id
}

output "lease_ipv4" {
  value = poolfuse_byok_lease.dev.ipv4
}
