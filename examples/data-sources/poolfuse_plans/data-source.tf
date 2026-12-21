data "poolfuse_plans" "selected" {
  provider_key  = "digitalocean"
  location      = "global:US:new-york"
  min_cpu       = 1
  min_memory_mb = 1024
}
