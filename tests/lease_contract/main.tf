# Contract suite for poolfuse_byok_lease, run against the real provider.
#
# Every run in this directory is `command = plan`. Planning never contacts the
# API as long as the configuration names its connection with `credential_id`
# (cloud/pool resolution is the only plan-time read), so the suite needs no
# credentials, no relay and no network. The provider is pointed at a loopback
# origin that nothing listens on, so an accidental API call fails loudly instead
# of reaching production.
#
# What this suite pins: native attribute aliases and native slugs resolving to
# the canonical attributes, the `ttl` duration spelling and its bounds, the
# `max_usd` decimal ceiling, and the optional creation_token.

terraform {
  required_providers {
    poolfuse = {
      source = "poolfuse/poolfuse"
    }
  }
}

provider "poolfuse" {
  api_url    = "http://127.0.0.1:1"
  api_key_id = "offline-plan-only"
  api_secret = "offline-plan-only-secret"
}

variable "ssh_public_key" {
  type        = string
  description = "Offline fixture key."
}

variable "ttl_probe" {
  type        = string
  default     = "3h"
  description = "Lifetime spelling the ttl suite varies."
}

variable "max_usd_probe" {
  type        = string
  default     = "0.50"
  description = "Ceiling the max_usd suite varies."
}

# The drop-in replacement for an hcloud_server block: every field uses the
# native spelling, and no creation_token is written.
resource "poolfuse_byok_lease" "native" {
  credential_id = "aaaaaaaa-1111-1111-1111-111111111111"
  name          = "contract-drop-in"
  server_type   = "cpx22"
  image         = "debian-13"
  location      = "fsn1"
  ssh_keys      = [var.ssh_public_key]
  user_data     = "#cloud-config\n"
  labels        = { environment = "test" }
  ttl           = "3h"
  max_usd       = "1.50"
}

# The canonical spelling, with an operator-supplied creation_token and the
# smallest accepted ceiling: one micro-dollar, the finest amount the API keeps.
resource "poolfuse_byok_lease" "canonical" {
  credential_id   = "aaaaaaaa-1111-1111-1111-111111111111"
  creation_token  = "lease-contract-2026"
  hostname        = "contract-canonical"
  plan_id         = "cx22"
  image_id        = "ubuntu-24.04"
  region          = "fsn1"
  ssh_public_keys = [var.ssh_public_key]
  ttl_seconds     = 3600
  max_usd         = "0.000001"
}

# Native slugs that only exist at a cloud provider, plus the smallest and
# largest accepted lifetime and ceiling, driven by variables.
resource "poolfuse_byok_lease" "probe" {
  credential_id = "aaaaaaaa-1111-1111-1111-111111111111"
  hostname      = "contract-probe"
  plan          = "t3.medium"
  image         = "debian-12"
  location      = "fsn1"
  ssh_keys      = [var.ssh_public_key]
  ttl           = var.ttl_probe
  max_usd       = var.max_usd_probe
}
