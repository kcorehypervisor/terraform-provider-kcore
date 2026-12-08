terraform {
  required_providers {
    kcore = {
      source = "kcorehypervisor/kcore"
    }
  }
}

variable "consul_token" {
  type      = string
  sensitive = true
}

resource "kcore_nix_config" "consul" {
  name = "consul"
  nix  = <<-NIX
    { params, ... }:
    {
      services.consul = {
        enable = true;
        extraConfig = {
          bind_addr = params.bindAddress;
        };
      };
    }
  NIX

  selector {
    labels = ["role=consul"]
  }

  params = jsonencode({
    bindAddress = {
      fromNode = {
        node = "node-103"
        fact = "host"
      }
    }
  })

  depends_on_configs = ["base-network"]

  ready {
    units           = ["consul.service"]
    tcp             = [8301]
    timeout_seconds = 300
  }

  rollout {
    max_parallel = 1
  }

  secret_files = {
    "consul-token" = var.consul_token
  }
}
