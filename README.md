# terraform-provider-hue

A Terraform provider that manages the **power-on behaviour** of Philips Hue
lights: what each bulb does when mains power comes back after a power cut or a
wall switch flip.

It started as the Terraform version of a small checkbox tool for setting
power-on behaviour in bulk. Instead of ticking lights in a browser, you declare
the behaviour you want and Terraform makes the bridge match it.

New to provider development? Read [LEARNING.md](LEARNING.md) alongside the code.

> [!WARNING]
> **Experimental.** The provider has been tested on a real Hue Bridge and
> validated with some lights, including the `custom` preset, but not with every
> light type or model. The automated tests run against an in-memory fake bridge
> (`internal/huetest`). [Back up your settings](#2-back-up-your-current-settings-before-connecting-terraform)
> before using it on your lights. Two behaviours the fake models are still
> unconfirmed on hardware: bulbs clamping a custom brightness, and bulbs
> silently ignoring a preset.

## Why manage Hue lights with Terraform?

For two or three bulbs, the Hue app is quicker. Terraform starts to pay off
when there are more lights than you want to tap through one by one:

- **One change, every light.** "All lights restore their state after a power
  cut" is one resource block with `for_each`, not thirty trips through the
  app's settings.
- **A preview before anything changes.** `terraform plan` lists exactly which
  lights will change and how. That is the dry-run mode the original tool
  needed, for free.
- **It notices drift.** If a setting is changed in the Hue app or a new bulb
  arrives with the default, the next plan shows it and the next apply puts it
  back.
- **Rebuilding is one command.** After a bridge reset or a house full of
  replacement bulbs, `terraform apply` restores the intended setup.
- **Bulbs that don't comply are reported.** Every write is read back, so a
  bulb that ignores a preset fails loudly instead of silently.
- **Your setup is written down.** The configuration documents how the house is
  meant to behave, and can be versioned and reviewed like any other code.

It is also a small, complete example of a modern Terraform provider, which is
why [LEARNING.md](LEARNING.md) exists.

## What it gives you

| Kind | Name | Purpose |
|---|---|---|
| Data source | `hue_lights` | Lists every light with its ID, name, room, and current preset |
| Data source | `hue_rooms` | Lists rooms and the light IDs in each |
| Data source | `hue_zones` | Lists zones and the light IDs in each |
| Resource | `hue_light_powerup` | Sets one light's power-on behaviour |

Full reference pages, in the format the Terraform Registry uses, are in
[`docs/`](docs/index.md).

```hcl
terraform {
  required_providers {
    hue = {
      source = "codycodes/hue"
    }
  }
}

provider "hue" {} # reads HUE_BRIDGE_ADDRESS and HUE_APPLICATION_KEY

data "hue_lights" "all" {}

# Every capable light restores its pre-outage state.
resource "hue_light_powerup" "all" {
  for_each = { for l in data.hue_lights.all.lights : l.id => l if l.supports_powerup }

  light_id = each.key
  preset   = "powerfail"
}
```

### Choosing lights by name or room

Resources take a light ID, because names can change and need not be unique.
Look IDs up by name with the data sources:

```hcl
data "hue_lights" "all" {}
data "hue_rooms" "all" {}

locals {
  # one() fails the plan unless exactly one light has this name.
  desk    = one([for l in data.hue_lights.all.lights : l if l.name == "Desk lamp"])
  bedroom = one([for r in data.hue_rooms.all.rooms : r if r.name == "Bedroom"])
}

resource "hue_light_powerup" "desk" {
  light_id = local.desk.id
  preset   = "powerfail"
}

resource "hue_light_powerup" "bedroom" {
  for_each = toset(local.bedroom.light_ids)

  light_id = each.value
  preset   = "last_on_state"
}
```

Each light is in at most one room, also shown as `room` on `hue_lights`.
Zones work the same way through `hue_zones`, and can overlap.

### Presets

| `preset` | Behaviour |
|---|---|
| `safety` | Bridge default: warm white at full brightness |
| `powerfail` | Restores the state at the moment power was lost |
| `last_on_state` | Restores the last state in which the light was on |
| `custom` | Uses `on`, `brightness` and a colour below |

With `custom`, `on` (bool) and `brightness` (0 to 100) are both optional.
Leaving one out means "keep whatever it was before the power cut". The same
goes for colour: set at most one of `color_temperature_mirek` (white, 153 cool
to 500 warm, within the light's own range) or `color_xy` (full-colour lights
only). The provider checks what the light supports before writing.

```hcl
resource "hue_light_powerup" "desk" {
  light_id   = "…"
  preset     = "custom"
  on         = true
  brightness = 100
}
```

### How the original requirements map to Terraform

| Original checkbox tool | Terraform equivalent |
|---|---|
| Table of lights and current presets | `data "hue_lights"` and `terraform state show` |
| Tick lights, apply a preset | `hue_light_powerup` resources, usually with `for_each` |
| Dry-run mode | `terraform plan` |
| Do not touch unchecked lights | Terraform only changes resources you declare |
| Read back after writing, report unsupported bulbs | Apply fails with "Light did not accept the preset" |
| Report clamped brightness | A warning, plus the `effective_brightness` attribute |
| Rate-limit writes to about 10 per second | Built into the client (`internal/hue`) |

## How it works

```
 you            terraform CLI                 this provider                 Hue Bridge
  │  plan/apply      │                             │                            │
  ├─────────────────►│  starts the binary, gRPC    │                            │
  │                  ├────────────────────────────►│  HTTPS /clip/v2            │
  │                  │   "read / plan / apply"     ├───────────────────────────►│
  │                  │◄────────────────────────────┤◄───────────────────────────┤
  │                  │   new state + diagnostics   │                            │
```

Terraform does not link against provider code. It launches the compiled
provider as a child process and sends it requests. The code has three layers:

| Path | Role |
|---|---|
| `main.go` | Starts the plugin server |
| `internal/provider/` | Terraform-facing code: schemas, and the Create/Read/Update/Delete methods |
| `internal/hue/` | Plain HTTP client for the bridge. Knows nothing about Terraform |
| `internal/huetest/` | Fake bridge used by the tests |
| `docs/` | Generated reference pages. Do not edit by hand |
| `templates/`, `examples/resources`, `examples/data-sources` | Inputs for the generated docs |
| `tools/fakebridge/` | Runs the fake bridge so you can try the provider by hand |
| `examples/` | Ready-to-run configurations |

What `hue_light_powerup` does on each operation:

- **Create and Update** send `PUT /resource/light/{id}` with the `powerup`
  body, then `GET` the light again and compare. A mismatched preset is an
  error. A different brightness is a warning, recorded in
  `effective_brightness`.
- **Read** fetches the light before every plan, so a change made in the Hue
  app shows up as drift and is corrected on the next apply.
- **Delete** cannot remove a setting that every light always has, so it resets
  the light to `safety`. The plan warns you about this.
- **Import** adopts a light by ID: `terraform import hue_light_powerup.desk <light-id>`.

## Setup

### 1. Find the bridge and create an application key

Find the bridge's IP in the Hue app (Settings → My Hue system → the bridge) or
from `https://discovery.meethue.com`, which also returns the bridge ID.

Press the link button on the bridge, then within 30 seconds:

```sh
curl -k -X POST https://<bridge-ip>/api \
  -d '{"devicetype":"terraform-provider-hue#laptop","generateclientkey":true}'
```

The `username` in the response is your application key. Treat it as a
password and keep it out of Git.

```sh
export HUE_BRIDGE_ADDRESS=<bridge-ip>
export HUE_APPLICATION_KEY=<username>
```

Step-by-step pairing, including storing the key in the macOS keychain, is in
[docs/index.md](docs/index.md#getting-an-application-key).

### 2. Back up your current settings before connecting Terraform

> [!WARNING]
> This provider is experimental. It has been validated on a real bridge with
> some lights, but not with every light type. Back up your lights' power-on settings before the
> first `terraform plan`, just to be safe. `terraform destroy` resets lights to
> the `safety` preset, not to what they were before, so the backup is your
> way back.

<details>
<summary><strong>Back up and restore commands</strong></summary>

With `HUE_BRIDGE_ADDRESS` and `HUE_APPLICATION_KEY` set from step 1. Getting a
key and taking a backup only read from the bridge; neither changes a light.

Save every light's current settings:

```sh
mkdir -p hue-backups
curl -sk -H "hue-application-key: $HUE_APPLICATION_KEY" \
  "https://$HUE_BRIDGE_ADDRESS/clip/v2/resource/light" \
  > "hue-backups/lights-$(date +%Y-%m-%d).json"
```

Check the backup lists each light with its preset:

```sh
jq -r '.data[] | [.metadata.name, (.powerup.preset // "no power-on support")] | @tsv' \
  hue-backups/lights-*.json
```

Restore it later, about five lights per second (change the date to your
backup's):

```sh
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

Each light should answer with an empty `errors` list. More detail, including
what happens if Terraform still manages a restored light, is in
[docs/index.md](docs/index.md#backing-up-and-restoring-power-on-settings).

</details>

### 3. Set the bridge ID so the certificate is checked

The bridge's HTTPS certificate comes from Signify's own root CAs and is issued
to the bridge ID, not its IP. Both Hue root CAs are built into the provider
([`certs/hue-root-ca.pem`](certs/hue-root-ca.pem)), so verification works with
no certificate files. Add the bridge ID so the provider also checks it reached
*your* bridge. Keep it in an environment variable rather than in your
configuration, so your bridge's ID never lands in Git. The bridge reports it
without a key:

```sh
export HUE_BRIDGE_ID=$(curl -sk "https://$HUE_BRIDGE_ADDRESS/api/0/config" | jq -r .bridgeid)
```

To use the same certificate with curl instead of `-k`, and to check its
fingerprints, see [Trusting the bridge certificate](docs/index.md#trusting-the-bridge-certificate).
`HUE_INSECURE_SKIP_VERIFY=true` still turns verification off, but is no longer
needed.

### Provider arguments

| Argument | Environment variable | Notes |
|---|---|---|
| `bridge_address` | `HUE_BRIDGE_ADDRESS` | Host or `host:port` |
| `application_key` | `HUE_APPLICATION_KEY` | Sensitive |
| `bridge_id` | `HUE_BRIDGE_ID` | Recommended, as the environment variable. The certificate must be issued to this ID |
| `ca_cert_pem` | | Replaces the built-in Hue root CAs. Normally unset |
| `insecure_skip_verify` | `HUE_INSECURE_SKIP_VERIFY` | Defaults to `false` |

### 4. Build and point Terraform at your build

The provider is not on the Terraform Registry, so tell Terraform to use your
local binary. Requires Go 1.21 or newer, which downloads the Go 1.27.4 toolchain
that `go.mod` asks for on first build, and Terraform 1.0 or newer.

```sh
make install          # installs to $(go env GOBIN), or ~/go/bin
```

Create `~/.terraformrc`:

```hcl
provider_installation {
  dev_overrides {
    "codycodes/hue" = "/Users/you/go/bin" # the directory, not the file
  }
  direct {}
}
```

With `dev_overrides` you skip `terraform init` and go straight to:

```sh
cd examples/all-lights
terraform plan
terraform apply
```

## Try it without touching real bulbs

```sh
make fakebridge
```

This starts the fake bridge with four lights (one normal, one that clamps
brightness, one that ignores `last_on_state`, one with no power-on support)
and prints the `export` lines to paste into another terminal.

## Testing

```sh
make test      # unit tests for the HTTP client
make testacc   # also runs Terraform itself against the fake bridge
```

`make testacc` needs a `terraform` binary on your `PATH`, or
`TF_ACC_TERRAFORM_PATH=/path/to/terraform`. Neither target needs a real bridge.

The acceptance tests cover create, in-place update, import, destroy, drift
correction, replacement when `light_id` changes, clamped brightness, bulbs that
reject a preset, bulbs with no power-on support, a light removed from the
bridge, config validation, and provider configuration from arguments and from
environment variables.

## Keeping your bridge ID out of Git

A bridge ID is the bridge's MAC address with `fffe` in the middle, so it
identifies one physical device. Keep yours in `HUE_BRIDGE_ID`, never in a file.
After cloning, turn on the hooks that block a commit containing one:

```sh
make hooks
```

The check looks for anything shaped like a bridge ID in staged files and commit
messages. Tests use made-up IDs listed in
[`.github/bridge-id-allowlist.txt`](.github/bridge-id-allowlist.txt). The
**Bridge ID check** workflow runs the same check on GitHub, as a backstop for
commits made without the hooks. By then the commit is already public, so the
hooks are what actually prevent a leak. To check the whole repository and its
history yourself:

```sh
make check-ids
```

## Documentation

`docs/` is generated by [tfplugindocs](https://github.com/hashicorp/terraform-plugin-docs)
from three inputs: the schema descriptions in the Go code, the example files
under `examples/`, and the page layouts in `templates/`. After changing any of
them, run:

```sh
make docs         # regenerate docs/
make docs-check   # check docs/ is complete and well formed
```

Both need `terraform` on your `PATH`. tfplugindocs is pinned in `go.mod` as a
Go tool, so there is nothing extra to install.

## Extending the provider

The provider starts with power-on behaviour, but the layout is general: one
HTTP client for the bridge, and a list of resources and data sources the
provider registers. Adding a capability touches the same places every time:

| Step | Where |
|---|---|
| 1. Call the new bridge endpoint | `internal/hue/client.go` (`get` and `do` handle auth, retries and rate limiting) |
| 2. Teach the fake bridge to answer it | `internal/huetest/bridge.go` |
| 3. Write the resource or data source | a new file in `internal/provider/` |
| 4. Register it | `Resources` or `DataSources` in `internal/provider/provider.go` |
| 5. Add acceptance tests | `internal/provider/provider_test.go` |
| 6. Add an example and regenerate the docs | `examples/`, then `make docs` |

`hue_rooms` and `hue_zones` are a worked example: one commit added the client
calls, the fake bridge support, the data sources, tests and docs.

Good next candidates, roughly easiest first:

| Idea | Kind | Bridge endpoint |
|---|---|---|
| Look up one light by name | Data source `hue_light` | `/resource/light` |
| Rename lights | Resource (`metadata.name`) | `/resource/light/{id}` |
| Create and manage zones | Resource `hue_zone` | `/resource/zone` |
| Scenes | Resource `hue_scene` | `/resource/scene` |
| Motion sensor sensitivity | Resource | `/resource/motion` |

Two cautions when growing it:

- **Manage settings, not live state.** Whether a light is on right now
  changes every time someone flips a switch. A resource for it would show
  drift on every plan. Settings that should stay put, such as power-on
  behaviour, names, zones and scenes, suit Terraform; moment-to-moment state
  does not.
- **Real create and delete.** Zones and scenes can actually be created and
  deleted, unlike power-on behaviour, so their resources use real IDs from the
  bridge and `Delete` removes them.

If the provider grows past power-on behaviour, widen the first line of this
README and the GitHub description to match, for example "Terraform provider
for Philips Hue: lights, rooms, zones and power-on behaviour as code". The
name `hue` already fits.

## Known limits

- Colour (`color_temperature_mirek`, `color_xy`) for `custom` is tested only
  against the fake bridge. How real bulbs round or clamp xy and out-of-gamut
  colours is unconfirmed.
- A failed apply can leave a light changed. The error tells you which light,
  and the next `terraform apply` retries it.
- Tested on a real bridge with some lights, not with every light type or
  model. If a light behaves differently, the error names it; please open an
  issue with the bridge's response.
- No automatic bridge discovery or pairing. Both are one-time manual steps above.
