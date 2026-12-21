variable "relay_url" {
  type = string
}

variable "relay_key_id" {
  type = string
}

variable "hetzner_marker" {
  type = string
}

variable "linode_token" {
  type      = string
  sensitive = true
}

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
