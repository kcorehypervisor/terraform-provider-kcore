resource "kcore_ceph_cluster" "archive" {
  name           = "lab"
  public_network = "10.10.0.0/24"
  size           = 3
  min_size       = 2

  ec_optimizations_default = true

  erasure_profile {
    name                 = "archive"
    plugin               = "isa"
    k                    = 4
    m                    = 2
    stripe_unit          = 16384
    crush_failure_domain = "host"
  }

  pool {
    name                     = "archive"
    application              = "rgw"
    pool_type                = "erasure"
    erasure_profile          = "archive"
    allow_ec_optimizations   = true
    allow_ec_overwrites      = false
    bulk                     = true
    pg_autoscale_mode        = "on"
    target_size_ratio_bp     = 4000
  }

  node {
    node_id    = "node-1"
    osd_device = "/dev/nvme0n1"
  }
}
