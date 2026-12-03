resource "kcore_registry_credential" "private" {
  name     = "private-registry"
  server   = "registry.example.com"
  username = "robot"
  password = var.registry_password
}
