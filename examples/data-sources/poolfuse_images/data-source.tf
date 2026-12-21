data "poolfuse_images" "ubuntu" {
  provider_key = "digitalocean"
  type         = "os"
  distribution = "ubuntu"
}
