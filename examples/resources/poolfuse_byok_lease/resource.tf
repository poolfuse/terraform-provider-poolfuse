variable "credential_id" {
  type = string
}

variable "ssh_public_key" {
  type = string
}

# creation_token is generated and kept in Terraform private state: no variable
# or resource block needs one.
resource "poolfuse_byok_lease" "build" {
  credential_id   = var.credential_id
  hostname        = "build-lease"
  region          = "fsn1"
  plan_id         = "cx23"
  image_id        = "ubuntu-24.04"
  ssh_public_keys = [var.ssh_public_key]
  ttl             = "30m"
  max_usd         = "0.10"
}

output "lease_expiration" {
  value = poolfuse_byok_lease.build.expires_at
}
