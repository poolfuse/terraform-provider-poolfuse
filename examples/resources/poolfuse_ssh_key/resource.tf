resource "poolfuse_ssh_key" "operator" {
  name       = "operator"
  public_key = file(pathexpand("~/.ssh/id_ed25519.pub"))
}
