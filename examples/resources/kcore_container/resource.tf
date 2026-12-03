resource "kcore_container" "web" {
  name                = "web"
  image               = "registry.example.com/myorg/web:1.27-alpine"
  registry_credential = kcore_registry_credential.private.name
  network             = "prod"
  restart_policy      = "unless-stopped"
  desired_state       = "running"
  cpus                = 1.0
  memory_bytes        = 536870912

  ports = ["8080:80"]

  env = {
    APP_ENV = "production"
  }

  volume {
    name       = "web-data"
    mount_path = "/var/lib/web"
    size_bytes = 1073741824
    backend    = "filesystem"
  }
}
