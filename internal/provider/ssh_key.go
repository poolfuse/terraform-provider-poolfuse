package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

type sshKeyResource struct {
	client *client.Client
}

type sshKeyModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	PublicKey   types.String `tfsdk:"public_key"`
	Fingerprint types.String `tfsdk:"fingerprint"`
	Adopted     types.Bool   `tfsdk:"adopted"`
}

var (
	_ resource.ResourceWithConfigure   = (*sshKeyResource)(nil)
	_ resource.ResourceWithImportState = (*sshKeyResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*sshKeyResource)(nil)
)

func newSSHKey() resource.Resource { return &sshKeyResource{} }

func (r *sshKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ssh_key"
}

func (r *sshKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configuredClient(req.ProviderData, &resp.Diagnostics)
}

func (r *sshKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Register an SSH public key for use when provisioning PoolFuse servers.",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Computed: true, Description: "SSH key ID."},
			"fingerprint": schema.StringAttribute{Computed: true, Description: "Fingerprint reported by the API."},
			"adopted": schema.BoolAttribute{Computed: true,
				Description: "True when the public key was already registered and this resource adopted that row instead of creating it."},
			"name": schema.StringAttribute{
				Required: true, Description: "SSH key name.",
				Validators:    []validator.String{stringvalidator.LengthBetween(1, 64)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"public_key": schema.StringAttribute{
				Required: true, Description: "Public key in OpenSSH format.",
				Validators:    []validator.String{stringvalidator.LengthAtLeast(32)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
		},
	}
}

func (r *sshKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key, adopted, err := r.client.CreateSSHKey(ctx, plan.Name.ValueString(), plan.PublicKey.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not register PoolFuse SSH key", err.Error())
		return
	}
	if adopted && key.Name != plan.Name.ValueString() {
		// The API holds this material under another name, and `name` cannot be
		// changed in place. Writing one name to state and another to config
		// would plan a replacement, i.e. delete a key this configuration may not
		// own, so stop before any write and let the operator decide.
		resp.Diagnostics.AddAttributeError(path.Root("name"), "SSH key already registered under another name",
			fmt.Sprintf("The API already holds this public key as %q (id %s). Set name = %q, or import it with `terraform import poolfuse_ssh_key.<name> %s`. Nothing was created or destroyed.",
				key.Name, key.ID, key.Name, key.ID))
		return
	}
	if adopted {
		resp.Diagnostics.AddWarning("Adopted an existing SSH key",
			fmt.Sprintf("A key with this material was already registered as %q (id %s). This resource now tracks that row: destroying it deletes the key, and deletion is refused while an active server references it.", key.Name, key.ID))
	}
	plan.ID = types.StringValue(key.ID)
	plan.Name = types.StringValue(key.Name)
	plan.Fingerprint = types.StringValue(key.Fingerprint)
	plan.Adopted = types.BoolValue(adopted)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// ModifyPlan keeps an adopted key's registered name. `name` is replace-only and
// the API cannot rename, so accepting a configured rename here would destroy a
// key another configuration registered.
func (r *sshKeyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var plan, state sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !state.Adopted.ValueBool() {
		return
	}
	if plan.PublicKey.ValueString() != state.PublicKey.ValueString() {
		return // different material is a different key: replacement is correct
	}
	if plan.Name.IsUnknown() || plan.Name.Equal(state.Name) {
		return
	}
	resp.Diagnostics.AddAttributeWarning(path.Root("name"), "Adopted SSH key keeps its registered name",
		fmt.Sprintf("This key was adopted as %q. Renaming it would delete a key this configuration did not create, so the configured name is ignored. Rename it in the PoolFuse dashboard, or remove this resource from state to manage it yourself.", state.Name.ValueString()))
	plan.Name = state.Name
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func (r *sshKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key, err := r.client.GetSSHKey(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read PoolFuse SSH key", err.Error())
		return
	}
	state.Name = types.StringValue(key.Name)
	state.Fingerprint = types.StringValue(key.Fingerprint)
	if strings.TrimSpace(state.PublicKey.ValueString()) != strings.TrimSpace(key.PublicKey) {
		state.PublicKey = types.StringValue(key.PublicKey)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *sshKeyResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("SSH key replacement required", "The PoolFuse API does not provide an SSH key update endpoint.")
}

func (r *sshKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	if err := r.client.DeleteSSHKey(ctx, state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Could not delete PoolFuse SSH key", err.Error())
	}
}

func (r *sshKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
