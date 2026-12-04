terraform {
  required_providers {
    hue = {
      source = "codycodes/hue"
    }
  }
}

provider "hue" {}

variable "light_name" {
  type        = string
  description = "Name of the light as shown in the Hue app."
}

data "hue_lights" "all" {}

locals {
  # one() fails the plan unless exactly one light has this name.
  light = one([for l in data.hue_lights.all.lights : l if l.name == var.light_name])
}

# Come back on at full brightness after a power cut.
resource "hue_light_powerup" "this" {
  light_id   = local.light.id
  preset     = "custom"
  on         = true
  brightness = 100
}

output "effective_brightness" {
  value = hue_light_powerup.this.effective_brightness
}
