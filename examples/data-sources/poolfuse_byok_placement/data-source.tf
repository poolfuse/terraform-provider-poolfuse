variable "credential_id" {
  type = string
}

data "poolfuse_byok_placement" "ubuntu" {
  credential_id = var.credential_id
  sort          = "price"

  requirements = {
    image_family   = "ubuntu"
    region         = "eu-central"
    min_vcpus      = 2
    min_memory_mib = 2048
    ipv4_required  = true
  }
}

output "top_placement" {
  value = data.poolfuse_byok_placement.ubuntu.top_match
}
