terraform {
  required_providers {
    hue = {
      source = "codycodes/hue"
    }
  }
}

# Address, key and bridge ID come from HUE_BRIDGE_ADDRESS, HUE_APPLICATION_KEY
# and HUE_BRIDGE_ID.
provider "hue" {}

data "hue_lights" "all" {}

# One hue_light_powerup per light that supports it, keyed by light ID.
resource "hue_light_powerup" "all" {
  for_each = { for l in data.hue_lights.all.lights : l.id => l if l.supports_powerup }

  light_id = each.key
  preset   = "powerfail"
}

output "skipped" {
  description = "Lights without configurable power-on behaviour."
  value       = [for l in data.hue_lights.all.lights : l.name if !l.supports_powerup]
}
