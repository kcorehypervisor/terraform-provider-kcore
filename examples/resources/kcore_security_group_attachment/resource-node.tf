resource "kcore_security_group" "mgmt" {
  name        = "limburg-mgmt"
  description = "source-restrict controller ports"

  chain {
    name   = "mgmt"
    policy = "return"
  }

  rule {
    protocol = "all"
    action   = "jump"
    jump     = "mgmt"
  }

  rule {
    chain       = "mgmt"
    protocol    = "tcp"
    host_port   = 22
    source_cidr = "192.168.40.0/24"
    iif         = "br0"
  }
}

resource "kcore_security_group_attachment" "mgmt_node" {
  security_group = kcore_security_group.mgmt.name
  target_kind    = "node"
  target_id      = "node-107"
  interface      = "br0"
}