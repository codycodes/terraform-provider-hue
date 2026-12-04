data "hue_lights" "all" {}

# Look up one light by its name in the Hue app.
locals {
  desk = one([for l in data.hue_lights.all.lights : l if l.name == "Desk lamp"])
}

# Every light that supports power-on settings, keyed by name.
# Fails with "Duplicate object key" if two lights share a name.
locals {
  capable_by_name = { for l in data.hue_lights.all.lights : l.name => l.id if l.supports_powerup }
}

output "desk_light_id" {
  value = local.desk.id
}
