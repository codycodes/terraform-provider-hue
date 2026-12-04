package provider

import (
	"context"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/codycodes/terraform-provider-hue/internal/hue"
)

var (
	_ datasource.DataSource              = &lightsDataSource{}
	_ datasource.DataSourceWithConfigure = &lightsDataSource{}
)

// NewLightsDataSource is registered in hueProvider.DataSources.
func NewLightsDataSource() datasource.DataSource {
	return &lightsDataSource{}
}

// A data source only reads. hue_lights lists every light so a configuration
// can loop over them with for_each instead of hard-coding IDs.
type lightsDataSource struct {
	client *hue.Client
}

type lightsModel struct {
	Lights []lightModel `tfsdk:"lights"`
}

type lightModel struct {
	ID              types.String `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	SupportsPowerup types.Bool   `tfsdk:"supports_powerup"`
	PowerupPreset   types.String `tfsdk:"powerup_preset"`
	Room            types.String `tfsdk:"room"`
}

func (d *lightsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_lights"
}

func (d *lightsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists every light known to the Hue Bridge.",
		Attributes: map[string]schema.Attribute{
			"lights": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "All lights, sorted by name.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "Light resource ID, for use as `light_id` in `hue_light_powerup`.",
						},
						"name": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "Name of the light as shown in the Hue app.",
						},
						"supports_powerup": schema.BoolAttribute{
							Computed:            true,
							MarkdownDescription: "Whether the light reports a configurable power-on behaviour.",
						},
						"powerup_preset": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "Current power-on preset. Null when `supports_powerup` is false.",
						},
						"room": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "Name of the room the light is in. Null when it is in no room.",
						},
					},
				},
			},
		},
	}
}

func (d *lightsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	// Terraform also calls Configure before the provider is configured, with nil data.
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*hue.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *hue.Client, got %T. This is a bug in the provider.", req.ProviderData))
		return
	}
	d.client = client
}

func (d *lightsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	lights, err := d.client.ListLights(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Hue lights", err.Error())
		return
	}
	rooms, err := d.client.ListRooms(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Hue rooms", err.Error())
		return
	}
	roomOf := map[string]string{}
	for _, r := range rooms {
		for _, id := range hue.LightIDs(r, lights) {
			roomOf[id] = r.Metadata.Name
		}
	}

	// A stable order keeps plans from showing changes when nothing changed.
	sort.Slice(lights, func(i, j int) bool {
		if lights[i].Metadata.Name != lights[j].Metadata.Name {
			return lights[i].Metadata.Name < lights[j].Metadata.Name
		}
		return lights[i].ID < lights[j].ID
	})

	state := lightsModel{Lights: []lightModel{}}
	for _, l := range lights {
		m := lightModel{
			ID:              types.StringValue(l.ID),
			Name:            types.StringValue(l.Metadata.Name),
			SupportsPowerup: types.BoolValue(l.Powerup != nil),
			PowerupPreset:   types.StringNull(),
			Room:            types.StringNull(),
		}
		if room, ok := roomOf[l.ID]; ok {
			m.Room = types.StringValue(room)
		}
		if l.Powerup != nil {
			m.PowerupPreset = types.StringValue(l.Powerup.Preset)
		}
		state.Lights = append(state.Lights, m)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
