---
page_title: "kcore_mail_servers Data Source - kcore"
subcategory: ""
description: |-
  List mail servers.
---

# kcore_mail_servers (Data Source)

List mail servers.

## Example Usage

```terraform
data "kcore_mail_servers" "all" {}
```

## Schema

### Read-Only

- `id` (String) The ID of this resource.
- `servers` (List of Object) Nested attributes: `name`, `generation`, `phase`, `message`, `admin_secret_set`.
