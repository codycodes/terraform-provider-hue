package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/float64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/codycodes/terraform-provider-hue/internal/hue"
)

// Each optional interface a resource implements unlocks one more feature.
// These assertions fail the build if a method signature drifts.
var (
	_ resource.Resource                   = &lightPowerupResource{}
	_ resource.ResourceWithConfigure      = &lightPowerupResource{}
	_ resource.ResourceWithValidateConfig = &lightPowerupResource{}
	_ resource.ResourceWithModifyPlan     = &lightPowerupResource{}
	_ resource.ResourceWithImportState    = &lightPowerupResource{}
)

// NewLightPowerupResource is registered in hueProvider.Resources.
func NewLightPowerupResource() resource.Resource {
	return &lightPowerupResource{}
}

type lightPowerupResource struct {
	client *hue.Client
}

// lightPowerupModel is the Go shape of the resource's config, plan and state.
// The types.* wrappers can hold null and unknown, which plain Go types cannot.
type lightPowerupModel struct {
	LightID             types.String  `tfsdk:"light_id"`
	Preset              types.String  `tfsdk:"preset"`
	On                  types.Bool    `tfsdk:"on"`
	Brightness          types.Float64 `tfsdk:"brightness"`
	EffectiveBrightness types.Float64 `tfsdk:"effective_brightness"`
}

func (r *lightPowerupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_light_powerup"
}

func (r *lightPowerupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages what a Hue light does when mains power returns.\n\n" +
			"A light always has some power-on behaviour, so this resource cannot truly be created or deleted. " +
			"Creating it writes the setting, and destroying it resets the light to the `safety` preset.",
		Attributes: map[string]schema.Attribute{
			"light_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "ID of the light resource on the bridge. Use the `hue_lights` data source to find it.",
				// Pointing at a different light is a different resource, not an
				// edit: Terraform must reset the old light and configure the new one.
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"preset": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Power-on preset. `safety` is the bridge default (warm white, full brightness), " +
					"`powerfail` restores the state at the moment power was lost, `last_on_state` restores the last state " +
					"in which the light was on, and `custom` uses `on` and `brightness`.",
				Validators: []validator.String{stringvalidator.OneOf(hue.Presets...)},
			},
			"on": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "With the `custom` preset, whether the light turns on (`true`) or stays off (`false`). When unset, the light keeps its previous on/off state.",
			},
			"brightness": schema.Float64Attribute{
				Optional:            true,
				MarkdownDescription: "With the `custom` preset, the brightness in percent from 0 to 100. When unset, the light keeps its previous brightness.",
				Validators:          []validator.Float64{float64validator.Between(0, 100)},
			},
			"effective_brightness": schema.Float64Attribute{
				Computed:            true,
				MarkdownDescription: "The brightness the bridge reports after applying `brightness`. It differs when the bulb clamps the value, for example to its minimum dim level.",
			},
		},
	}
}

func (r *lightPowerupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*hue.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *hue.Client, got %T. This is a bug in the provider.", req.ProviderData))
		return
	}
	r.client = client
}

// ValidateConfig checks rules that span several attributes. It runs during
// `terraform validate` and `terraform plan`, without contacting the bridge.
func (r *lightPowerupResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config lightPowerupModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// An unknown preset (for example from a variable not yet resolved) cannot
	// be judged yet. Terraform validates again once it is known.
	if config.Preset.IsUnknown() || config.Preset.IsNull() || config.Preset.ValueString() == hue.PresetCustom {
		return
	}
	detail := fmt.Sprintf("This attribute only applies when preset is %q, but preset is %q.", hue.PresetCustom, config.Preset.ValueString())
	if !config.On.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("on"), "Attribute requires the custom preset", detail)
	}
	if !config.Brightness.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("brightness"), "Attribute requires the custom preset", detail)
	}
}

// ModifyPlan adjusts the plan Terraform proposes before the user sees it.
func (r *lightPowerupResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// A null plan means the resource is being destroyed.
	if req.Plan.Raw.IsNull() {
		resp.Diagnostics.AddWarning("Light will be reset to the safety preset",
			"A light's power-on behaviour cannot be deleted. Destroying this resource resets the light to the bridge default, the safety preset.")
		return
	}

	var plan lightPowerupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// effective_brightness is computed, so Terraform shows it as
	// "(known after apply)" whenever anything changes. When no brightness is
	// requested the result is certain to be null, and saying so now gives a
	// more precise plan.
	if plan.Brightness.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("effective_brightness"), types.Float64Null())...)
	}
}

func (r *lightPowerupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan lightPowerupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *lightPowerupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan lightPowerupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// apply writes the planned power-up behaviour, reads it back, and checks that
// the bulb actually took it. Create and Update are the same call on the bridge.
func (r *lightPowerupResource) apply(ctx context.Context, plan *lightPowerupModel, diags *diag.Diagnostics) {
	id := plan.LightID.ValueString()
	want := hue.Powerup{Preset: plan.Preset.ValueString(), Configured: true}
	if want.Preset == hue.PresetCustom {
		want.On = &hue.PowerupOn{Mode: hue.ModePrevious}
		if !plan.On.IsNull() {
			want.On = &hue.PowerupOn{Mode: hue.ModeOn, On: &hue.OnState{On: plan.On.ValueBool()}}
		}
		want.Dimming = &hue.PowerupDimming{Mode: hue.ModePrevious}
		if !plan.Brightness.IsNull() {
			want.Dimming = &hue.PowerupDimming{Mode: hue.ModeDimming, Dimming: &hue.DimmingState{Brightness: plan.Brightness.ValueFloat64()}}
		}
	}

	tflog.Debug(ctx, "writing light power-up behaviour", map[string]any{"light_id": id, "preset": want.Preset})
	if err := r.client.SetPowerup(ctx, id, want); err != nil {
		diags.AddError("Unable to set power-on behaviour", fmt.Sprintf("Light %s: %s", id, err))
		return
	}

	light, err := r.client.GetLight(ctx, id)
	if err != nil {
		diags.AddError("Unable to read back power-on behaviour", fmt.Sprintf("Light %s: %s", id, err))
		return
	}
	got := light.Powerup
	name := light.Metadata.Name
	if got == nil {
		diags.AddError("Light does not support power-on behaviour", fmt.Sprintf("Light %q (%s) reports no power-up configuration.", name, id))
		return
	}
	if got.Preset != want.Preset {
		diags.AddAttributeError(path.Root("preset"), "Light did not accept the preset",
			fmt.Sprintf("Light %q (%s) was asked for preset %q but reports %q. This bulb probably does not support that preset.", name, id, want.Preset, got.Preset))
		return
	}

	plan.EffectiveBrightness = types.Float64Null()
	if want.Preset != hue.PresetCustom {
		return
	}
	if gotOn := readOn(got); !gotOn.Equal(plan.On) {
		diags.AddAttributeError(path.Root("on"), "Light did not accept the on setting",
			fmt.Sprintf("Light %q (%s) was asked for on = %s but reports %s.", name, id, plan.On, gotOn))
		return
	}
	gotBrightness := readBrightness(got)
	if plan.Brightness.IsNull() != gotBrightness.IsNull() {
		diags.AddAttributeError(path.Root("brightness"), "Light did not accept the brightness setting",
			fmt.Sprintf("Light %q (%s) was asked for brightness = %s but reports %s.", name, id, plan.Brightness, gotBrightness))
		return
	}
	// State must hold exactly the planned value of a configured attribute, or
	// Terraform fails with "Provider produced inconsistent result after apply".
	// The value the bulb really uses therefore goes into a separate computed
	// attribute.
	plan.EffectiveBrightness = gotBrightness
	if !gotBrightness.Equal(plan.Brightness) {
		diags.AddAttributeWarning(path.Root("brightness"), "Light clamped the brightness",
			fmt.Sprintf("Light %q (%s) was asked for %g%% but stores %g%%. See effective_brightness.", name, id, plan.Brightness.ValueFloat64(), gotBrightness.ValueFloat64()))
	}
}

// Read refreshes state from the bridge. Terraform calls it before every plan,
// which is how changes made outside Terraform (drift) are noticed.
func (r *lightPowerupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state lightPowerupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.LightID.ValueString()

	light, err := r.client.GetLight(ctx, id)
	if errors.Is(err, hue.ErrNotFound) {
		// The light was removed from the bridge. Dropping it from state makes
		// Terraform plan to create it again instead of failing.
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read light", fmt.Sprintf("Light %s: %s", id, err))
		return
	}
	if light.Powerup == nil {
		resp.Diagnostics.AddError("Light does not support power-on behaviour",
			fmt.Sprintf("Light %q (%s) reports no power-up configuration, so it cannot be managed by hue_light_powerup.", light.Metadata.Name, id))
		return
	}

	state.Preset = types.StringValue(light.Powerup.Preset)
	remote := types.Float64Null()
	state.On = types.BoolNull()
	if light.Powerup.Preset == hue.PresetCustom {
		state.On = readOn(light.Powerup)
		remote = readBrightness(light.Powerup)
	}
	// If the bridge still reports the value seen after the last apply, the
	// configured brightness stands, even if the bulb clamped it. Anything else
	// is drift (or an import), and the bridge's value becomes the state.
	if !remote.Equal(state.EffectiveBrightness) {
		state.Brightness = remote
	}
	state.EffectiveBrightness = remote

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *lightPowerupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state lightPowerupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.LightID.ValueString()

	err := r.client.SetPowerup(ctx, id, hue.Powerup{Preset: hue.PresetSafety, Configured: true})
	// A light that no longer exists is already as deleted as it can be.
	if err != nil && !errors.Is(err, hue.ErrNotFound) {
		resp.Diagnostics.AddError("Unable to reset power-on behaviour", fmt.Sprintf("Light %s: %s", id, err))
	}
}

// ImportState lets `terraform import hue_light_powerup.x <light-id>` adopt a
// light. It only records the ID; Terraform then calls Read to fill in the rest.
func (r *lightPowerupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("light_id"), req, resp)
}

// readOn returns the explicit on/off choice of a custom power-up config, or
// null when the light keeps its previous state.
func readOn(p *hue.Powerup) types.Bool {
	if p.On != nil && p.On.Mode == hue.ModeOn && p.On.On != nil {
		return types.BoolValue(p.On.On.On)
	}
	return types.BoolNull()
}

// readBrightness returns the explicit brightness of a custom power-up config,
// or null when the light keeps its previous brightness.
func readBrightness(p *hue.Powerup) types.Float64 {
	if p.Dimming != nil && p.Dimming.Mode == hue.ModeDimming && p.Dimming.Dimming != nil {
		return types.Float64Value(p.Dimming.Dimming.Brightness)
	}
	return types.Float64Null()
}
