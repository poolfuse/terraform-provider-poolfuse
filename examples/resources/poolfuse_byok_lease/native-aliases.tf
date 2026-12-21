# Drop-in replacement for an hcloud_server block. The native attribute names,
# native plan/image/location slugs, and user_data/labels are accepted as-is.
# cloud = "hetzner" uses the account's only validated Hetzner connection;
# set credential_id or pool when the account has several.
resource "poolfuse_byok_lease" "web" {
  cloud       = "hetzner"
  name        = "web-01"
  server_type = "cpx22"
  image       = "debian-13"
  location    = "fsn1"
  ssh_keys    = [var.operator_public_key]
  user_data   = file("${path.module}/cloud-init.yaml")
  labels      = { environment = "staging" }
  ttl         = "8h"
  max_usd     = "1.50"
}

output "web_ipv4" {
  value = poolfuse_byok_lease.web.ipv4
}
