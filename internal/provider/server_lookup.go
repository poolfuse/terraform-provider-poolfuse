package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

type serverLookup struct {
	client *client.Client
}

type lookupModel struct {
	ID        types.String      `tfsdk:"id"`
	Provider  types.String      `tfsdk:"provider_key"`
	Plan      types.String      `tfsdk:"plan"`
	Location  types.String      `tfsdk:"location"`
	Image     types.String      `tfsdk:"image"`
	Hostname  types.String      `tfsdk:"hostname"`
	Labels    map[string]string `tfsdk:"labels"`
	SSHKeyIDs []string          `tfsdk:"ssh_key_ids"`
	Status    types.String      `tfsdk:"status"`
	Power     types.String      `tfsdk:"power_state"`
	IPv4      types.String      `tfsdk:"ipv4"`
	IPv6      types.String      `tfsdk:"ipv6"`
}

func newServerLookup() datasource.DataSource { return &serverLookup{} }

func (d *serverLookup) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_server"
}

func (d *serverLookup) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configuredClient(req.ProviderData, &resp.Diagnostics)
}

func (d *serverLookup) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Read a PoolFuse server by resource ID.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Required: true, Description: "Server resource ID.",
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"provider_key": text("Upstream provider key when available."),
			"plan":         text("Upstream plan ID when available."),
			"location":     text("Canonical location code when available."),
			"image":        text("Canonical image code when available."),
			"hostname":     text("Server hostname when available."),
			"status":       text("Server lifecycle phase."),
			"power_state":  text("Power state reported by the API when available."),
			"ipv4":         text("Preferred IPv4 address when available."),
			"ipv6":         text("Preferred IPv6 address when available."),
			"labels":       schema.MapAttribute{Computed: true, ElementType: types.StringType, Description: "Server labels."},
			"ssh_key_ids":  schema.SetAttribute{Computed: true, ElementType: types.StringType, Description: "Registered SSH key IDs."},
		},
	}
}

func (d *serverLookup) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var model lookupModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r, err := d.client.GetServer(ctx, model.ID.ValueString(), false)
	if err != nil {
		resp.Diagnostics.AddError("Could not read PoolFuse server", err.Error())
		return
	}
	model.Provider = nullableString(r.Spec.Provider)
	model.Plan = nullableString(r.Spec.Plan)
	model.Location = nullableString(r.Spec.Location)
	model.Image = nullableString(r.Spec.Image)
	model.Hostname = nullableString(r.Spec.Hostname)
	if model.Hostname.IsNull() {
		model.Hostname = nullableString(r.Status.Hostname)
	}
	model.Status = nullableString(r.LifecyclePhase())
	model.Power = nullableString(r.Status.PowerState)
	model.IPv4 = nullableString(r.Address(4))
	model.IPv6 = nullableString(r.Address(6))
	model.Labels = r.Labels
	if model.Labels == nil {
		model.Labels = map[string]string{}
	}
	model.SSHKeyIDs = r.Spec.SSHKeyIDs
	if model.SSHKeyIDs == nil {
		model.SSHKeyIDs = []string{}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}
