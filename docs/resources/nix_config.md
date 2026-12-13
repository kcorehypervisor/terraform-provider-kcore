---
page_title: "kcore_nix_config Resource - kcore"
subcategory: ""
description: |-
  Applies an operator-owned NixOS module fragment to selected kcoreOS nodes.
---

# kcore_nix_config (Resource)

`kcore_nix_config` stores a NixOS module under `/etc/nixos/operator.d` on the selected nodes. Create and update return only after every selected node reports the new generation as `applied`.

The `nix` attribute contains the full module text. `params` is a JSON object; use `jsonencode()` for nested literals and `fromNode` or `fromConfig` references.

Secret values travel separately from the Nix source. `secret_files` maps basenames to write-only content under `/etc/kcore/secrets/<config>/`. Terraform keeps those values in state, although CLI output marks them sensitive. Read returns only `secret_file_names`.

## Example Usage

```terraform
resource "kcore_nix_config" "chrony" {
  name = "chrony"
  nix  = file("${path.module}/chrony.nix")

  selector {
    node_ids = ["node-103", "node-113"]
  }

  params = jsonencode({
    ntpServer = "192.168.40.1"
  })

  ready {
    units           = ["chronyd.service"]
    timeout_seconds = 300
  }
}
```

See `examples/nix-config/main.tf` for selectors, dependencies, readiness checks, rollout settings, and secret files.

## Schema

### Required

- `name` (String) Immutable NixConfig name.
- `nix` (String) Full Nix module contents.
- `selector` (Block) One selector block. Set at least one of:
  - `node_ids` (Set of String)
  - `labels` (Set of String)
  - `datacenters` (Set of String)
  - `all_nodes` (Boolean)
  - `controllers_only` (Boolean)

### Optional

- `params` (String) JSON object passed to the module as `params`. Defaults to `{}`.
- `depends_on_configs` (Set of String) NixConfig names mapped to API field `dependsOn`.
- `ready` (Block)
  - `units` (Set of String) Systemd units that must be active.
  - `tcp` (Set of Number) Local TCP ports that must accept connections.
  - `timeout_seconds` (Number) Zero uses the controller default.
- `rollout` (Block)
  - `max_parallel` (Number) Maximum concurrent nodes. Defaults to 1.
- `secret_files` (Map of String, Sensitive) Secret basename to write-only content.
- `timeouts` (Block) Create and update default to 30 minutes.

### Read-Only

- `id` (String)
- `generation` (Number)
- `operator` (String)
- `nix_sha256` (String)
- `secret_file_names` (List of String)
- `node_status` (List of Object), containing `node_id`, `observed_generation`, `phase`, `message`, `sha256`, `toplevel`, and `outputs_json`.
