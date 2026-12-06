package provider_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/codycodes/terraform-provider-hue/internal/hue"
	"github.com/codycodes/terraform-provider-hue/internal/huetest"
	"github.com/codycodes/terraform-provider-hue/internal/provider"
)

// These are acceptance tests: each one runs the real `terraform` binary
// against this provider, served in-process. They are skipped unless TF_ACC=1.
// Instead of a physical bridge they talk to the fake in internal/huetest.

// factories tells the test framework how to start the provider under the
// local name "hue".
var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"hue": providerserver.NewProtocol6WithError(provider.New("test")()),
}

// providerConfig returns a provider block pointing at the fake bridge.
func providerConfig(b *huetest.Bridge) string {
	return fmt.Sprintf(`
provider "hue" {
  bridge_address  = %q
  application_key = %q
  ca_cert_pem     = <<-EOT
%sEOT
}
`, b.Address(), huetest.Key, b.CACertPEM())
}

const addr = "hue_light_powerup.test"

func TestAccLightPowerup_lifecycle(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "light-1", Name: "Desk"})
	defer b.Close()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		// Runs after the final destroy: the light must be back on "safety".
		CheckDestroy: func(*terraform.State) error {
			return expectPreset(b, "light-1", hue.PresetSafety)
		},
		Steps: []resource.TestStep{
			{ // Create with a plain preset.
				Config: providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id = "light-1"
  preset   = "last_on_state"
}`,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("preset"), knownvalue.StringExact("last_on_state")),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("brightness"), knownvalue.Null()),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("effective_brightness"), knownvalue.Null()),
				},
				Check: func(*terraform.State) error {
					return expectPreset(b, "light-1", hue.PresetLastOnState)
				},
			},
			{ // Update in place to a custom configuration.
				Config: providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id   = "light-1"
  preset     = "custom"
  on         = true
  brightness = 100
}`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("on"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("brightness"), knownvalue.Float64Exact(100)),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("effective_brightness"), knownvalue.Float64Exact(100)),
				},
				Check: func(*terraform.State) error {
					p := b.Powerup("light-1")
					if p.Preset != hue.PresetCustom || p.On.Mode != hue.ModeOn || !p.On.On.On ||
						p.Dimming.Mode != hue.ModeDimming || p.Dimming.Dimming.Brightness != 100 {
						return fmt.Errorf("bridge has unexpected powerup: %+v", p)
					}
					return nil
				},
			},
			{ // Import must reproduce the same state from the light ID alone.
				ResourceName:                         addr,
				ImportState:                          true,
				ImportStateId:                        "light-1",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "light_id",
			},
			{ // Custom with nothing set keeps the previous on state and brightness.
				Config: providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id = "light-1"
  preset   = "custom"
}`,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("on"), knownvalue.Null()),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("effective_brightness"), knownvalue.Null()),
				},
				Check: func(*terraform.State) error {
					p := b.Powerup("light-1")
					if p.On.Mode != hue.ModePrevious || p.Dimming.Mode != hue.ModePrevious {
						return fmt.Errorf("bridge has unexpected powerup: %+v", p)
					}
					return nil
				},
			},
		},
	})
}

func TestAccLightPowerup_clampedBrightness(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "light-1", Name: "Desk", MinDimLevel: 2})
	defer b.Close()

	config := providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id   = "light-1"
  preset     = "custom"
  on         = true
  brightness = 0
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("brightness"), knownvalue.Float64Exact(0)),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("effective_brightness"), knownvalue.Float64Exact(2)),
				},
			},
			{ // The clamped value must not show up as a change on the next plan.
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccLightPowerup_drift(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "light-1", Name: "Desk"})
	defer b.Close()

	config := providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id   = "light-1"
  preset     = "custom"
  on         = true
  brightness = 40
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config},
			{ // Someone changes the brightness in the Hue app.
				PreConfig: func() {
					p := b.Powerup("light-1")
					p.Dimming.Dimming.Brightness = 75
					b.SetPowerup("light-1", *p)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error {
					if got := b.Powerup("light-1").Dimming.Dimming.Brightness; got != 40 {
						return fmt.Errorf("brightness is %v, want 40 restored", got)
					}
					return nil
				},
			},
			{ // Someone changes the whole preset.
				PreConfig: func() { b.SetPowerup("light-1", hue.Powerup{Preset: hue.PresetPowerfail, Configured: true}) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: func(*terraform.State) error { return expectPreset(b, "light-1", hue.PresetCustom) },
			},
		},
	})
}

func TestAccLightPowerup_replaceOnLightChange(t *testing.T) {
	b := huetest.NewBridge(
		huetest.FakeLight{ID: "light-1", Name: "Desk"},
		huetest.FakeLight{ID: "light-2", Name: "Shelf"},
	)
	defer b.Close()

	config := func(id string) string {
		return providerConfig(b) + fmt.Sprintf(`
resource "hue_light_powerup" "test" {
  light_id = %q
  preset   = "powerfail"
}`, id)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config("light-1")},
			{
				Config: config("light-2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: func(*terraform.State) error {
					if err := expectPreset(b, "light-1", hue.PresetSafety); err != nil {
						return err
					}
					return expectPreset(b, "light-2", hue.PresetPowerfail)
				},
			},
		},
	})
}

func TestAccLightPowerup_unsupported(t *testing.T) {
	b := huetest.NewBridge(
		huetest.FakeLight{ID: "picky", Name: "Third party", IgnoredPresets: []string{hue.PresetLastOnState}},
		huetest.FakeLight{ID: "old", Name: "Old bulb", NoPowerup: true},
	)
	defer b.Close()

	config := func(id string) string {
		return providerConfig(b) + fmt.Sprintf(`
resource "hue_light_powerup" "test" {
  light_id = %q
  preset   = "last_on_state"
}`, id)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			// The bridge answers 200 but the bulb keeps its old preset. Only
			// the read-back catches this.
			{Config: config("picky"), ExpectError: regexp.MustCompile(`Light did not accept the preset`)},
			{Config: config("old"), ExpectError: regexp.MustCompile(`no\s+powerup\s+feature`)},
			{Config: config("missing"), ExpectError: regexp.MustCompile(`not\s+found`)},
		},
	})
}

func TestAccLightPowerup_lightRemovedFromBridge(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "light-1", Name: "Desk"})
	defer b.Close()

	config := providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id = "light-1"
  preset   = "powerfail"
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config},
			{ // Read drops the vanished light from state, so Terraform plans a create.
				PreConfig:          func() { b.RemoveLight("light-1") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestAccLightPowerup_validation(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "light-1", Name: "Desk"})
	defer b.Close()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id   = "light-1"
  preset     = "safety"
  brightness = 50
}`,
				ExpectError: regexp.MustCompile(`Attribute requires the custom preset`),
			},
			{
				Config: providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id = "light-1"
  preset   = "disco"
}`,
				ExpectError: regexp.MustCompile(`Invalid Attribute Value Match`),
			},
			{
				Config: providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id   = "light-1"
  preset     = "custom"
  brightness = 101
}`,
				ExpectError: regexp.MustCompile(`Invalid Attribute Value`),
			},
		},
	})
	if b.Writes() != 0 {
		t.Fatalf("invalid configurations caused %d writes to the bridge", b.Writes())
	}
}

// This is the original bulk use case: one preset for every capable light.
func TestAccLights_dataSourceDrivesResources(t *testing.T) {
	b := huetest.NewBridge(
		huetest.FakeLight{ID: "light-2", Name: "Shelf"},
		huetest.FakeLight{ID: "light-1", Name: "Desk"},
		huetest.FakeLight{ID: "old", Name: "Old bulb", NoPowerup: true},
	)
	defer b.Close()

	lights := tfjsonpath.New("lights")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig(b) + `
data "hue_lights" "all" {}

locals {
  capable = [for l in data.hue_lights.all.lights : l.id if l.supports_powerup]
}

# Real configurations should prefer for_each (see the README). The test
# framework cannot read back for_each instances, so this test uses count.
resource "hue_light_powerup" "all" {
  count    = length(local.capable)
  light_id = local.capable[count.index]
  preset   = "last_on_state"
}`,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("data.hue_lights.all", lights, knownvalue.ListSizeExact(3)),
					// Sorted by name: Desk, Old bulb, Shelf.
					statecheck.ExpectKnownValue("data.hue_lights.all", lights.AtSliceIndex(0), knownvalue.ObjectExact(map[string]knownvalue.Check{
						"id":               knownvalue.StringExact("light-1"),
						"name":             knownvalue.StringExact("Desk"),
						"supports_powerup": knownvalue.Bool(true),
						"powerup_preset":   knownvalue.StringExact("safety"),
						"room":             knownvalue.Null(),
					})),
					statecheck.ExpectKnownValue("data.hue_lights.all", lights.AtSliceIndex(1).AtMapKey("supports_powerup"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue("data.hue_lights.all", lights.AtSliceIndex(1).AtMapKey("powerup_preset"), knownvalue.Null()),
					bridgeCheck(func() error {
						for _, id := range []string{"light-1", "light-2"} {
							if err := expectPreset(b, id, hue.PresetLastOnState); err != nil {
								return err
							}
						}
						if b.Writes() != 2 {
							return fmt.Errorf("want exactly 2 writes, got %d", b.Writes())
						}
						return nil
					}),
				},
			},
		},
	})
}

func TestAccProvider_configErrors(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "light-1", Name: "Desk"})
	defer b.Close()
	t.Setenv("HUE_BRIDGE_ADDRESS", "")
	t.Setenv("HUE_APPLICATION_KEY", "")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config:      `data "hue_lights" "all" {}`,
				ExpectError: regexp.MustCompile(`Missing Hue Bridge address(.|\n)*Missing Hue application key`),
			},
			{
				Config: fmt.Sprintf(`
provider "hue" {
  bridge_address  = %q
  application_key = "wrong"
  insecure_skip_verify = true
}
data "hue_lights" "all" {}`, b.Address()),
				ExpectError: regexp.MustCompile(`rejected the application key`),
			},
		},
	})
}

func TestAccProvider_environmentVariables(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "light-1", Name: "Desk"})
	defer b.Close()
	t.Setenv("HUE_BRIDGE_ADDRESS", b.Address())
	t.Setenv("HUE_APPLICATION_KEY", huetest.Key)
	t.Setenv("HUE_INSECURE_SKIP_VERIFY", "true")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config: `data "hue_lights" "all" {}`,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.hue_lights.all", tfjsonpath.New("lights"), knownvalue.ListSizeExact(1)),
			},
		}},
	})
}

// bridgeCheck adapts a function that inspects the fake bridge into a
// statecheck.StateCheck, the interface behind ConfigStateChecks.
type bridgeCheck func() error

func (f bridgeCheck) CheckState(_ context.Context, _ statecheck.CheckStateRequest, resp *statecheck.CheckStateResponse) {
	resp.Error = f()
}

func expectPreset(b *huetest.Bridge, id, want string) error {
	p := b.Powerup(id)
	if p == nil {
		return fmt.Errorf("light %s has no powerup on the bridge", id)
	}
	if p.Preset != want {
		return fmt.Errorf("light %s has preset %q on the bridge, want %q", id, p.Preset, want)
	}
	return nil
}

func TestAccRoomsAndZones(t *testing.T) {
	b := huetest.NewBridge(
		huetest.FakeLight{ID: "lamp", Name: "Lamp", Room: "Living room", Zones: []string{"Downstairs"}},
		huetest.FakeLight{ID: "ceiling", Name: "Ceiling", Room: "Living room", Zones: []string{"Downstairs"}},
		huetest.FakeLight{ID: "bedside", Name: "Bedside", Room: "Bedroom"},
		huetest.FakeLight{ID: "loose", Name: "Loose"},
	)
	defer b.Close()

	rooms := tfjsonpath.New("rooms")
	lights := tfjsonpath.New("lights")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config: providerConfig(b) + `
data "hue_rooms" "all" {}
data "hue_zones" "all" {}
data "hue_lights" "all" {}

locals {
  living_room = one([for r in data.hue_rooms.all.rooms : r if r.name == "Living room"])
}

# Configure only the lights in one room.
resource "hue_light_powerup" "living_room" {
  count    = length(local.living_room.light_ids)
  light_id = local.living_room.light_ids[count.index]
  preset   = "powerfail"
}`,
			ConfigStateChecks: []statecheck.StateCheck{
				// Sorted by name: Bedroom, Living room.
				statecheck.ExpectKnownValue("data.hue_rooms.all", rooms, knownvalue.ListSizeExact(2)),
				statecheck.ExpectKnownValue("data.hue_rooms.all", rooms.AtSliceIndex(1), knownvalue.ObjectExact(map[string]knownvalue.Check{
					"id":        knownvalue.StringExact(huetest.GroupID("room", "Living room")),
					"name":      knownvalue.StringExact("Living room"),
					"archetype": knownvalue.StringExact("other"),
					"light_ids": knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("ceiling"), knownvalue.StringExact("lamp")}),
				})),
				statecheck.ExpectKnownValue("data.hue_zones.all", tfjsonpath.New("zones").AtSliceIndex(0).AtMapKey("light_ids"), knownvalue.ListSizeExact(2)),
				// Lights sorted by name: Bedside, Ceiling, Lamp, Loose.
				statecheck.ExpectKnownValue("data.hue_lights.all", lights.AtSliceIndex(0).AtMapKey("room"), knownvalue.StringExact("Bedroom")),
				statecheck.ExpectKnownValue("data.hue_lights.all", lights.AtSliceIndex(3).AtMapKey("room"), knownvalue.Null()),
				bridgeCheck(func() error {
					for _, id := range []string{"lamp", "ceiling"} {
						if err := expectPreset(b, id, hue.PresetPowerfail); err != nil {
							return err
						}
					}
					return expectPreset(b, "bedside", hue.PresetSafety)
				}),
			},
		}},
	})
}

func TestAccLightPowerup_color(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "light-1", Name: "Desk", ColorTemperature: true, Color: true})
	defer b.Close()

	config := func(color string) string {
		return providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id = "light-1"
  preset   = "custom"
  on       = true
` + color + `
}`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: config(`color_temperature_mirek = 366`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("color_temperature_mirek"), knownvalue.Int64Exact(366)),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("color_xy"), knownvalue.Null()),
					bridgeCheck(func() error {
						c := b.Powerup("light-1").Color
						if c == nil || c.Mode != hue.ModeColorTemperature || c.ColorTemperature.Mirek != 366 {
							return fmt.Errorf("bridge has unexpected colour: %+v", c)
						}
						return nil
					}),
				},
			},
			{
				ResourceName:                         addr,
				ImportState:                          true,
				ImportStateId:                        "light-1",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "light_id",
			},
			{ // Switch to a full colour.
				Config: config(`color_xy = { x = 0.675, y = 0.322 }`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("color_temperature_mirek"), knownvalue.Null()),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("color_xy").AtMapKey("x"), knownvalue.Float64Exact(0.675)),
					bridgeCheck(func() error {
						c := b.Powerup("light-1").Color
						if c == nil || c.Mode != hue.ModeColor || c.Color.XY != (hue.XY{X: 0.675, Y: 0.322}) {
							return fmt.Errorf("bridge has unexpected colour: %+v", c)
						}
						return nil
					}),
				},
			},
			{ // The bridge rounding xy is not drift.
				PreConfig: func() {
					p := b.Powerup("light-1")
					p.Color.Color.XY = hue.XY{X: 0.6751, Y: 0.3219}
					b.SetPowerup("light-1", *p)
				},
				Config: config(`color_xy = { x = 0.675, y = 0.322 }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{ // Someone picks another colour in the Hue app.
				PreConfig: func() {
					p := b.Powerup("light-1")
					p.Color.Color.XY = hue.XY{X: 0.2, Y: 0.2}
					b.SetPowerup("light-1", *p)
				},
				Config: config(`color_xy = { x = 0.675, y = 0.322 }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
			},
			{ // Unsetting the colour keeps the previous one.
				Config: config(``),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("color_xy"), knownvalue.Null()),
					bridgeCheck(func() error {
						if c := b.Powerup("light-1").Color; c == nil || c.Mode != hue.ModePrevious {
							return fmt.Errorf("bridge has unexpected colour: %+v", c)
						}
						return nil
					}),
				},
			},
		},
	})
}

func TestAccLightPowerup_colorUnsupported(t *testing.T) {
	b := huetest.NewBridge(
		huetest.FakeLight{ID: "white", Name: "White bulb"},
		huetest.FakeLight{ID: "ambiance", Name: "Ambiance", ColorTemperature: true},
	)
	defer b.Close()

	config := func(id, color string) string {
		return providerConfig(b) + fmt.Sprintf(`
resource "hue_light_powerup" "test" {
  light_id = %q
  preset   = "custom"
  %s
}`, id, color)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config("white", `color_temperature_mirek = 300`), ExpectError: regexp.MustCompile(`Light has no colour temperature`)},
			{Config: config("ambiance", `color_xy = { x = 0.5, y = 0.4 }`), ExpectError: regexp.MustCompile(`Light has no colour`)},
			{Config: config("ambiance", `color_temperature_mirek = 480`), ExpectError: regexp.MustCompile(`supports 153 to 454 mirek, not 480`)},
			{ // A white-only bulb on the custom preset gets no colour object.
				Config: config("white", ``),
				Check: func(*terraform.State) error {
					if c := b.Powerup("white").Color; c != nil {
						return fmt.Errorf("white bulb was sent a colour: %+v", c)
					}
					return nil
				},
			},
		},
	})
}

func TestAccLightPowerup_colorValidation(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "light-1", Name: "Desk", ColorTemperature: true, Color: true})
	defer b.Close()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id                = "light-1"
  preset                  = "safety"
  color_temperature_mirek = 300
}`,
				ExpectError: regexp.MustCompile(`Attribute requires the custom preset`),
			},
			{
				Config: providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id                = "light-1"
  preset                  = "custom"
  color_temperature_mirek = 300
  color_xy                = { x = 0.5, y = 0.4 }
}`,
				ExpectError: regexp.MustCompile(`Invalid Attribute Combination`),
			},
			{
				Config: providerConfig(b) + `
resource "hue_light_powerup" "test" {
  light_id = "light-1"
  preset   = "custom"
  color_xy = { x = 1.5, y = 0.4 }
}`,
				ExpectError: regexp.MustCompile(`Invalid Attribute Value`),
			},
		},
	})
	if b.Writes() != 0 {
		t.Fatalf("invalid configurations caused %d writes to the bridge", b.Writes())
	}
}
