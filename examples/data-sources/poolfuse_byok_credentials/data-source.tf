data "poolfuse_byok_credentials" "connections" {}

output "validated_connections" {
  value = {
    for connection in data.poolfuse_byok_credentials.connections.credentials :
    connection.id => connection.label
    if connection.status == "validated"
  }
}
