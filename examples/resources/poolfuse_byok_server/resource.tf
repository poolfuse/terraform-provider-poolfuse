variable "credential_id" {
  type = string
}

variable "ssh_public_key" {
  type = string
}

resource "poolfuse_byok_server" "worker" {
  credential_id   = var.credential_id
  hostname        = "build-worker"
  region          = "fsn1"
  plan_id         = "cx23"
  image_id        = "ubuntu-24.04"
  ssh_public_keys = [var.ssh_public_key]
  labels          = { environment = "development" }
  desired_power   = "running"
}

output "server_ipv4" {
  value = poolfuse_byok_server.worker.ipv4
}
