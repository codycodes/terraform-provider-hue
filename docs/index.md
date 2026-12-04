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

!> **Experimental provider.** It has been tested on a real Hue Bridge and validated with some lights, including the `custom` preset, but not with every light type or model. Before connecting Terraform to your bridge, [back up your lights' power-on settings](#backing-up-and-restoring-power-on-settings), just to be safe.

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

The bridge serves HTTPS with a certificate from Signify's own root CAs rather than a public CA, issued to the bridge ID rather than its IP address. The provider has both Hue root CAs built in, so verification works with no certificate setup:

| Root CA | Used by | SHA-256 fingerprint |
|---|---|---|
| `C=NL, O=Philips Hue, CN=root-bridge` | Bridges from 2017 on | `F0:BD:8E:65:09:E8:2F:77:4D:63:BC:00:9D:53:88:C9:69:FE:3D:CF:7D:6D:54:1D:63:51:B7:2B:89:8D:8A:CF` |
| `C=NL, O=Signify Hue, CN=Hue Root CA 01` | Bridges updated from 2025 on | `D8:B8:94:48:B2:AF:8E:16:76:18:5A:C0:72:19:EE:9D:CB:C8:F0:1C:12:2A:02:6A:2A:4B:7B:5C:FE:03:28:B8` |

Both are in [`certs/hue-root-ca.pem`](https://github.com/codycodes/terraform-provider-hue/blob/main/certs/hue-root-ca.pem), with where they came from. Signify publishes them in its [HTTPS guidance for Hue developers](https://developers.meethue.com/develop/application-design-guidance/using-https/), which needs a free developer account.

### Set the bridge ID

Without a bridge ID, the provider checks only that the certificate comes from a Hue root, so any Hue bridge on the network would be accepted. With it, the certificate must belong to your bridge.

Set it as an environment variable, not in your configuration, so your bridge's ID never ends up in a file or a Git repository. The bridge reports its own ID without a key:

```shell
export HUE_BRIDGE_ID=$(curl -sk "https://$HUE_BRIDGE_ADDRESS/api/0/config" | jq -r .bridgeid)
```

Upper or lower case both work. With `HUE_BRIDGE_ADDRESS`, `HUE_APPLICATION_KEY` and `HUE_BRIDGE_ID` set, the provider block can stay empty:

```terraform
provider "hue" {}
```

Every setting can come from an environment variable: `HUE_BRIDGE_ADDRESS`, `HUE_APPLICATION_KEY`, `HUE_BRIDGE_ID` and `HUE_INSECURE_SKIP_VERIFY`. The `bridge_id` argument also works, for example from a Terraform variable, but don't commit a real ID.

### Use the certificate with curl

Download the bundle and check its fingerprints against the table above:

```shell
curl -fsSLo hue-root-ca.pem \
  https://raw.githubusercontent.com/codycodes/terraform-provider-hue/main/certs/hue-root-ca.pem
openssl crl2pkcs7 -nocrl -certfile hue-root-ca.pem | openssl pkcs7 -print_certs -noout
openssl x509 -in hue-root-ca.pem -noout -fingerprint -sha256
```

The last command shows the first certificate's fingerprint only.

curl checks the certificate against the host name in the URL, so call the bridge by its ID, in lower case, and use `--resolve` to tell curl the IP address. This replaces `-k` in every command on this page:

With `HUE_BRIDGE_ID` set as above:

```shell
curl --cacert hue-root-ca.pem \
  --resolve "$HUE_BRIDGE_ID:443:$HUE_BRIDGE_ADDRESS" \
  -H "hue-application-key: $HUE_APPLICATION_KEY" \
  "https://$HUE_BRIDGE_ID/clip/v2/resource/light"
```

A certificate error here means the bridge, or something pretending to be it, did not present a certificate for that ID from a Hue root.

### Other options

- **`ca_cert_pem`** replaces the built-in roots, for example `ca_cert_pem = file("${path.module}/hue-root-ca.pem")`. Only needed if Signify adds a new root before the provider does.
- **`insecure_skip_verify = true`** turns verification off. Anyone able to intercept traffic on your network could then read the application key, so prefer setting `HUE_BRIDGE_ID`.

## Running with HCP Terraform

HCP Terraform's own runners cannot reach a bridge on a home network. Use a workspace in local execution mode, so plan and apply run on your machine and HCP Terraform stores the state, or an HCP Terraform agent running on the same network as the bridge.

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `application_key` (String, Sensitive) Hue application key (the `username` returned when pairing). Can also be set with the `HUE_APPLICATION_KEY` environment variable.
- `bridge_address` (String) IP address or hostname of the Hue Bridge, optionally with a port. Can also be set with the `HUE_BRIDGE_ADDRESS` environment variable.
- `bridge_id` (String) The bridge's 16-character ID. When set, the bridge's TLS certificate must have been issued to this ID, which proves Terraform reached your bridge and not another device. Recommended. Prefer setting it with `HUE_BRIDGE_ID` so the ID stays out of your configuration.
- `ca_cert_pem` (String) PEM encoded CA certificates to trust instead of the Hue root CAs built into the provider. Normally left unset.
- `insecure_skip_verify` (Boolean) Skip TLS certificate verification. Defaults to `false`. Rarely needed, because the provider already trusts the Hue root CAs. Can also be enabled with `HUE_INSECURE_SKIP_VERIFY=true`.
