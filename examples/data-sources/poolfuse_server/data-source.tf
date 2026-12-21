variable "server_id" {
  type = string
}

data "poolfuse_server" "existing" {
  id = var.server_id
}
