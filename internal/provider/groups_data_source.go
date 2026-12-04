package provider

import (
	"context"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/codycodes/terraform-provider-hue/internal/hue"
)

var (
	_ datasource.DataSource              = &groupsDataSource{}
	_ datasource.DataSourceWithConfigure = &groupsDataSource{}
)

// Rooms and zones have the same shape on the bridge, so one Go type serves
// both data sources. Only the endpoint and the wording differ.
type groupKind struct {
	typeSuffix string // hue_<typeSuffix>
	plural     string
	about      string
	list       func(*hue.Client, context.Context) ([]hue.Group, error)
}

var (
	roomKind = groupKind{
		typeSuffix: "rooms",
		plural:     "rooms",
		about:      "Lists every room on the Hue Bridge with the lights in it. A light is in at most one room.",
		list:       (*hue.Client).ListRooms,
	}
	zoneKind = groupKind{
		typeSuffix: "zones",
		plural:     "zones",
		about:      "Lists every zone on the Hue Bridge with the lights in it. Unlike rooms, zones can overlap, so a light can be in several.",
		list:       (*hue.Client).ListZones,
	}
)

// NewRoomsDataSource is registered in hueProvider.DataSources.
func NewRoomsDataSource() datasource.DataSource { return &groupsDataSource{kind: roomKind} }

// NewZonesDataSource is registered in hueProvider.DataSources.
func NewZonesDataSource() datasource.DataSource { return &groupsDataSource{kind: zoneKind} }

type groupsDataSource struct {
	kind   groupKind
	client *hue.Client
}

type groupModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Archetype types.String `tfsdk:"archetype"`
	LightIDs  []string     `tfsdk:"light_ids"`
}

func (d *groupsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.kind.typeSuffix
}

func (d *groupsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: d.kind.about,
		Attributes: map[string]schema.Attribute{
			// "rooms" or "zones". Read sets it by path, so the Go model does
			// not need a struct tag naming it.
			d.kind.plural: schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: fmt.Sprintf("All %s, sorted by name.", d.kind.plural),
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "Resource ID on the bridge.",
						},
						"name": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "Name as shown in the Hue app.",
						},
						"archetype": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "The icon type chosen in the Hue app, such as `living_room` or `bedroom`.",
						},
						"light_ids": schema.ListAttribute{
							Computed:            true,
							ElementType:         types.StringType,
							MarkdownDescription: "IDs of the lights it contains, sorted. Use them as `light_id` in `hue_light_powerup`.",
						},
					},
				},
			},
		},
	}
}

func (d *groupsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *groupsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	groups, err := d.kind.list(d.client, ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Hue "+d.kind.plural, err.Error())
		return
	}
	lights, err := d.client.ListLights(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Hue lights", err.Error())
		return
	}

	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Metadata.Name != groups[j].Metadata.Name {
			return groups[i].Metadata.Name < groups[j].Metadata.Name
		}
		return groups[i].ID < groups[j].ID
	})

	out := []groupModel{}
	for _, g := range groups {
		out = append(out, groupModel{
			ID:        types.StringValue(g.ID),
			Name:      types.StringValue(g.Metadata.Name),
			Archetype: types.StringValue(g.Metadata.Archetype),
			LightIDs:  hue.LightIDs(g, lights),
		})
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(d.kind.plural), out)...)
}
