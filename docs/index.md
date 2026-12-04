---
page_title: "Provider: Hue"
description: |-
  Manage the power-on behaviour of Philips Hue lights through a Hue Bridge on your local network.
---

# Hue Provider

The Hue provider manages what Philips Hue lights do when mains power comes back, for example after a power cut or a wall switch is flipped. It talks to a Hue Bridge over the local network using the bridge's CLIP v2 API.

| Name | Kind | Use it to |
|---|---|---|
| [`hue_light_powerup`](resources/light_powerup.md) | Resource | Set one light's power-on behaviour |
| [`hue_lights`](data-sources/lights.md) | Data source | List lights with their names, rooms and current presets |
| [`hue_rooms`](data-sources/rooms.md) | Data source | List rooms and the lights in each |
| [`hue_zones`](data-sources/zones.md) | Data source | List zones and the lights in each |

!> **Experimental provider.** It has only been tested against a simulated bridge, not real bulbs. Before connecting Terraform to your bridge, [back up your lights' power-on settings](#backing-up-and-restoring-power-on-settings), just to be safe.

Terraform refers to lights by ID. To work by name, read `hue_lights`, `hue_rooms` or `hue_zones` and filter on `name`, as the examples on each page show.

## Example usage

```terraform
terraform {
  required_providers {
    hue = {
      source = "codycodes/hue"
    }
  }
}

provider "hue" {}

data "hue_lights" "all" {}

# Every capable light restores its state from before the outage.
resource "hue_light_powerup" "all" {
  for_each = { for l in data.hue_lights.all.lights : l.id => l if l.supports_powerup }

  light_id = each.key
  preset   = "powerfail"
}
```

## Getting an application key

The bridge only answers requests that carry an application key, which it hands out once someone physically presses its link button. You only do this once per computer or tool.

1. **Find the bridge's IP address and ID.** Open `https://discovery.meethue.com` on the same network. It returns the bridge's `internalipaddress` and its `id`. The Hue app also shows the IP under Settings, Bridges, then the bridge's info page.
2. **Press the round link button** on top of the bridge.
3. **Within 30 seconds, request a key:**

   ```shell
   curl -k -X POST "https://<bridge-ip>/api" \
     -d '{"devicetype":"terraform-provider-hue#laptop","generateclientkey":true}'
   ```

   `-k` is needed because the bridge's certificate is not signed by a public CA (see below). `devicetype` is only a label for the key, in the form `app#device`.

4. **Read the response.** Success looks like this; the `username` is the application key:

   ```json
   [{"success":{"username":"1a2B3c4D5e6F...","clientkey":"0123ABCD..."}}]
   ```

   The `clientkey` is only for Hue Entertainment streaming, and this provider does not use it. If the response says `link button not pressed`, press the button again and rerun the command within 30 seconds.

5. **Store the key like a password**, and pass it to Terraform with the `HUE_APPLICATION_KEY` environment variable rather than writing it into configuration or committing it. On macOS, the login keychain works well, and the key then also appears in the Passwords app:

   ```shell
   security add-generic-password -a "$USER" -s hue-application-key -w '<username>'
   export HUE_APPLICATION_KEY="$(security find-generic-password -a "$USER" -s hue-application-key -w)"
   ```

   Put the `export` line in your shell profile to load the key in every new terminal.

## Backing up and restoring power-on settings

!> Do this before connecting Terraform to your bridge. This provider is experimental, and a backup is the only way to return lights to the settings they had before Terraform.

Before Terraform changes anything, save the bridge's current light data. Destroying a `hue_light_powerup` resets the light to `safety`, not to its setting from before Terraform, so this backup is the way back. It records each light's complete power-on setting, including custom on/off and brightness, and contains no application key.

<details>
<summary><strong>Back up and restore commands</strong></summary>

With `HUE_BRIDGE_ADDRESS` and `HUE_APPLICATION_KEY` set:

```shell
mkdir -p hue-backups
curl -sk -H "hue-application-key: $HUE_APPLICATION_KEY" \
  "https://$HUE_BRIDGE_ADDRESS/clip/v2/resource/light" \
  > "hue-backups/lights-$(date +%Y-%m-%d).json"
```

Check the backup by listing each light's name and preset ([jq](https://jqlang.org) is included with macOS 15 and later):

```shell
jq -r '.data[] | [.metadata.name, (.powerup.preset // "no power-on support")] | @tsv' \
  hue-backups/lights-*.json
```

To restore, send each saved setting back, about five lights per second so the bridge is not flooded. The `configured` field is reported by the bridge but not sent back:

```shell
jq -c '.data[] | select(.powerup != null) | {id, powerup: (.powerup | del(.configured))}' \
  hue-backups/lights-2026-12-04.json |
while read -r row; do
  curl -sk -X PUT -H "hue-application-key: $HUE_APPLICATION_KEY" \
    -d "$(echo "$row" | jq -c '{powerup}')" \
    "https://$HUE_BRIDGE_ADDRESS/clip/v2/resource/light/$(echo "$row" | jq -r .id)"
  echo
  sleep 0.2
done
```

Each light should answer with an empty `errors` list. If a restored light is also managed by Terraform, the next plan shows the difference as drift; remove the resource from configuration, or run `terraform state rm` on it, if the backup should win.

</details>

## Trusting the bridge certificate

The bridge serves HTTPS with a certificate that is signed by the Hue root CA rather than a public CA, and issued to the bridge ID rather than its IP address. Choose one of:

- **Verify the certificate (recommended).** Set `ca_cert_pem` to the Hue root CA certificate from the Hue developer documentation, and `bridge_id` to the ID that `https://discovery.meethue.com` reports.
- **Skip verification.** Set `insecure_skip_verify = true` or `HUE_INSECURE_SKIP_VERIFY=true`. This is simpler, but anyone able to intercept traffic on your network could read the application key.

```terraform
# Settings can come from environment variables instead:
# HUE_BRIDGE_ADDRESS, HUE_APPLICATION_KEY, HUE_BRIDGE_ID, HUE_INSECURE_SKIP_VERIFY.
provider "hue" {
  bridge_address = "192.168.1.20"
  bridge_id      = "ecb5fafffe123456"
  ca_cert_pem    = file("${path.module}/hue-root-ca.pem")

  # Keep the key out of the configuration; set HUE_APPLICATION_KEY instead.
}
```

## Running with HCP Terraform

HCP Terraform's own runners cannot reach a bridge on a home network. Use a workspace in local execution mode, so plan and apply run on your machine and HCP Terraform stores the state, or an HCP Terraform agent running on the same network as the bridge.

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `application_key` (String, Sensitive) Hue application key (the `username` returned when pairing). Can also be set with the `HUE_APPLICATION_KEY` environment variable.
- `bridge_address` (String) IP address or hostname of the Hue Bridge, optionally with a port. Can also be set with the `HUE_BRIDGE_ADDRESS` environment variable.
- `bridge_id` (String) Bridge ID, used as the name expected in the bridge's TLS certificate. Hue bridges are issued a certificate for their ID, not their IP address. Can also be set with `HUE_BRIDGE_ID`.
- `ca_cert_pem` (String) PEM encoded CA certificate to trust for the bridge, normally the Signify root CA from the Hue developer documentation.
- `insecure_skip_verify` (Boolean) Skip TLS certificate verification. Defaults to `false`. Can also be enabled with `HUE_INSECURE_SKIP_VERIFY=true`.
