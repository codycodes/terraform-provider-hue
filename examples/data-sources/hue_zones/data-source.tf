data "hue_zones" "all" {}

locals {
  downstairs = one([for z in data.hue_zones.all.zones : z if z.name == "Downstairs"])
}

resource "hue_light_powerup" "downstairs" {
  for_each = toset(local.downstairs.light_ids)

  light_id = each.value
  preset   = "powerfail"
}
