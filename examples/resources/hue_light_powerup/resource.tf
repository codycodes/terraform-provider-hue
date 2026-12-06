# Restore the state each light had when the power went out.
resource "hue_light_powerup" "desk" {
  light_id = "4a1c9b2e-0d3f-4e5a-9b8c-7d6e5f4a3b2c"
  preset   = "powerfail"
}

# Always come back on at full brightness.
resource "hue_light_powerup" "hallway" {
  light_id   = "9f8e7d6c-5b4a-4392-8170-6f5e4d3c2b1a"
  preset     = "custom"
  on         = true
  brightness = 100
}

# Come back on dimmed, in warm white (366 mirek is about 2700 K).
resource "hue_light_powerup" "nightstand" {
  light_id                = "2b3c4d5e-6f70-4812-9a3b-4c5d6e7f8091"
  preset                  = "custom"
  on                      = true
  brightness              = 30
  color_temperature_mirek = 366
}

# Come back on in red, on a full-colour light.
resource "hue_light_powerup" "porch" {
  light_id = "5e6f7081-92a3-44b5-8c6d-7e8f90a1b2c3"
  preset   = "custom"
  on       = true
  color_xy = { x = 0.675, y = 0.322 }
}

# Every light in one room, found by the room's name.
data "hue_rooms" "all" {}

locals {
  bedroom = one([for r in data.hue_rooms.all.rooms : r if r.name == "Bedroom"])
}

resource "hue_light_powerup" "bedroom" {
  for_each = toset(local.bedroom.light_ids)

  light_id = each.value
  preset   = "last_on_state"
}
