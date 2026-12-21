variable "provider_key" {
  type = string
}

variable "plan" {
  type = string
}

variable "location" {
  type = string
}

variable "image" {
  type = string
}

variable "ssh_key_ids" {
  type    = set(string)
  default = []
}

variable "accept_quote" {
  type        = bool
  default     = false
  description = "Set to true after reviewing the quoted terms."
}

resource "poolfuse_server" "web" {
  provider_key = var.provider_key
  plan         = var.plan
  location     = var.location
  image        = var.image
  hostname     = "web-01"
  ssh_key_ids  = var.ssh_key_ids
  labels       = { environment = "example" }
  accept_quote = var.accept_quote
}
