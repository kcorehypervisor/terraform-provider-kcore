resource "kcore_mail_server" "mx" {
  name = "mx"
  spec = jsonencode({
    node     = "node-a"
    hostname = "mail.example.com"
    extraHostnames = [
      "autoconfig.example.com",
      "mta-sts.example.com",
    ]
    acme = {
      email   = "postmaster@example.com"
      staging = true
    }
    httpPort    = 8080
    manageSieve = false
  })
  admin_secret = var.mail_admin_secret
}
