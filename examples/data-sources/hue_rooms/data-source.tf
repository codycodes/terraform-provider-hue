data "hue_rooms" "all" {}

# Light IDs per room name.
output "lights_by_room" {
  value = { for r in data.hue_rooms.all.rooms : r.name => r.light_ids }
}
