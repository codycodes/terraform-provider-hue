// Package provider implements the Terraform side of the Hue provider.
package provider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/codycodes/terraform-provider-hue/internal/hue"
)

// This line makes the compiler check that hueProvider satisfies the interface.
var _ provider.Provider = &hueProvider{}

type hueProvider struct {
	version string
}

// New returns the function Terraform's plugin server uses to create the provider.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &hueProvider{version: version}
	}
}

// hueProviderModel mirrors the provider schema. The tfsdk tags must match
// the attribute names exactly.
type hueProviderModel struct {
	BridgeAddress      types.String `tfsdk:"bridge_address"`
	ApplicationKey     types.String `tfsdk:"application_key"`
	BridgeID           types.String `tfsdk:"bridge_id"`
	CACertPEM          types.String `tfsdk:"ca_cert_pem"`
	InsecureSkipVerify types.Bool   `tfsdk:"insecure_skip_verify"`
}

// Metadata sets the prefix every resource and data source name starts with.
func (p *hueProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "hue"
	resp.Version = p.version
}

func (p *hueProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the power-on (power recovery) behaviour of Philips Hue lights through a Hue Bridge on the local network.",
		Attributes: map[string]schema.Attribute{
			"bridge_address": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "IP address or hostname of the Hue Bridge, optionally with a port. Can also be set with the `HUE_BRIDGE_ADDRESS` environment variable.",
			},
			"application_key": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "Hue application key (the `username` returned when pairing). Can also be set with the `HUE_APPLICATION_KEY` environment variable.",
			},
			"bridge_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The bridge's 16-character ID. When set, the bridge's TLS certificate must have been issued to this ID, which proves Terraform reached your bridge and not another device. Recommended. Prefer setting it with `HUE_BRIDGE_ID` so the ID stays out of your configuration.",
			},
			"ca_cert_pem": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "PEM encoded CA certificates to trust instead of the Hue root CAs built into the provider. Normally left unset.",
			},
			"insecure_skip_verify": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Skip TLS certificate verification. Defaults to `false`. Rarely needed, because the provider already trusts the Hue root CAs. Can also be enabled with `HUE_INSECURE_SKIP_VERIFY=true`.",
			},
		},
	}
}

// Configure runs once per Terraform operation, before any resource is touched.
// It builds the API client and hands it to resources and data sources.
func (p *hueProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config hueProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A value is "unknown" when it comes from something Terraform has not
	// created yet. The client cannot be built from a value that does not exist.
	for name, value := range map[string]interface{ IsUnknown() bool }{
		"bridge_address":       config.BridgeAddress,
		"application_key":      config.ApplicationKey,
		"bridge_id":            config.BridgeID,
		"ca_cert_pem":          config.CACertPEM,
		"insecure_skip_verify": config.InsecureSkipVerify,
	} {
		if value.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown provider configuration value",
				"The provider cannot be configured because "+name+" is not known until apply. Set it to a static value or use the environment variable.")
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}

	// Explicit configuration wins over environment variables.
	address := firstNonEmpty(config.BridgeAddress.ValueString(), os.Getenv("HUE_BRIDGE_ADDRESS"))
	key := firstNonEmpty(config.ApplicationKey.ValueString(), os.Getenv("HUE_APPLICATION_KEY"))
	bridgeID := firstNonEmpty(config.BridgeID.ValueString(), os.Getenv("HUE_BRIDGE_ID"))
	insecure := os.Getenv("HUE_INSECURE_SKIP_VERIFY") == "true"
	if !config.InsecureSkipVerify.IsNull() {
		insecure = config.InsecureSkipVerify.ValueBool()
	}

	if address == "" {
		resp.Diagnostics.AddAttributeError(path.Root("bridge_address"), "Missing Hue Bridge address",
			"Set bridge_address in the provider block or the HUE_BRIDGE_ADDRESS environment variable.")
	}
	if key == "" {
		resp.Diagnostics.AddAttributeError(path.Root("application_key"), "Missing Hue application key",
			"Set application_key in the provider block or the HUE_APPLICATION_KEY environment variable. See the README for how to pair with the bridge.")
	}
	if resp.Diagnostics.HasError() {
		return
	}

	client, err := hue.NewClient(hue.Config{
		Address:            address,
		ApplicationKey:     key,
		BridgeID:           bridgeID,
		CACertPEM:          config.CACertPEM.ValueString(),
		InsecureSkipVerify: insecure,
	})
	if err != nil {
		resp.Diagnostics.AddError("Invalid Hue provider configuration", err.Error())
		return
	}

	// Whatever is stored here arrives in each resource's Configure method.
	resp.ResourceData = client
	resp.DataSourceData = client
}

func (p *hueProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{NewLightPowerupResource}
}

func (p *hueProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{NewLightsDataSource, NewRoomsDataSource, NewZonesDataSource}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
