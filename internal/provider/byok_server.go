package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

type byokServerResource struct{ client *client.Client }

var (
	_ resource.ResourceWithImportState = (*byokServerResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*byokServerResource)(nil)
)

type byokServerModel struct {
	byokAccessModel
	ID                 types.String `tfsdk:"id"`
	CreationToken      types.String `tfsdk:"creation_token"`
	CredentialID       types.String `tfsdk:"credential_id"`
	Cloud              types.String `tfsdk:"cloud"`
	Pool               types.String `tfsdk:"pool"`
	Hostname           types.String `tfsdk:"hostname"`
	Region             types.String `tfsdk:"region"`
	PlanID             types.String `tfsdk:"plan_id"`
	ImageID            types.String `tfsdk:"image_id"`
	Labels             types.Map    `tfsdk:"labels"`
	VolumeIDs          types.List   `tfsdk:"volume_ids"`
	DesiredPower       types.String `tfsdk:"desired_power"`
	Phase              types.String `tfsdk:"phase"`
	ProviderInstanceID types.String `tfsdk:"provider_instance_id"`
	IPv4               types.String `tfsdk:"ipv4"`
	IPv6               types.String `tfsdk:"ipv6"`
	CreatedAt          types.Int64  `tfsdk:"created_at"`
}

func newByokServer() resource.Resource { return &byokServerResource{} }

func (r *byokServerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_byok_server"
}

func (r *byokServerResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configuredClient(req.ProviderData, &resp.Diagnostics)
}

func (r *byokServerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := map[string]schema.Attribute{
		"id": byokID(),
		"creation_token": schema.StringAttribute{
			Optional: true, Computed: true, Description: "Optional override for the creation token. The provider generates one and keeps it in Terraform private state, so it never has to be written in HCL. When set, keep it unchanged across retries; a deliberate recreation needs a fresh token.",
			Validators:    []validator.String{byokCreationToken},
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
		},
		"credential_id": schema.StringAttribute{
			Optional: true, Computed: true, Description: "ID of the BYOC credential to use. Omit it and set cloud or pool to resolve one of the tenant's validated connections.",
			Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
		},
		"cloud": schema.StringAttribute{
			Optional: true, Description: `Provider key whose only validated BYOC connection is used, for example "hetzner" or "digitalocean". More than one matching connection is an error; pin one with credential_id or pool.`,
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			Validators:    []validator.String{stringvalidator.LengthBetween(1, 64)},
		},
		"pool": schema.StringAttribute{
			Optional: true, Description: "Label of the BYOC connection to use, optionally narrowed by cloud. More than one matching connection is an error.",
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			Validators:    []validator.String{stringvalidator.LengthBetween(1, 64)},
		},
		"hostname": byokInput("Server hostname.", true, byokHostname),
		"region":   byokInput("Provider region or location identifier.", true, stringvalidator.LengthBetween(1, 128)),
		"plan_id":  byokInput("Provider plan identifier.", true, stringvalidator.LengthBetween(1, 128)),
		"image_id": byokInput("Image identifier accepted by the API.", true, stringvalidator.LengthBetween(1, 256)),
		"labels": schema.MapAttribute{Optional: true, Computed: true, ElementType: types.StringType,
			Description: "Labels for the server. Changed in place through POST /v1/byok/servers/{id}/labels; the server is not recreated. An empty map removes all labels; omitting the attribute leaves labels unmanaged. The API accepts at most 10 labels.",
			Validators:  []validator.Map{mapvalidator.SizeAtMost(10)}},
		"volume_ids": schema.ListAttribute{Optional: true, ElementType: types.StringType,
			Description:   "Volume IDs to attach on creation.",
			PlanModifiers: []planmodifier.List{listplanmodifier.RequiresReplace()},
			Validators:    []validator.List{listvalidator.SizeBetween(1, 7)}},
		"desired_power": schema.StringAttribute{Optional: true, Computed: true,
			Default: stringdefault.StaticString("running"), Validators: []validator.String{stringvalidator.OneOf("running", "stopped")},
			Description: "Desired power state. Defaults to running."},
		"phase":                byokOutput("Current BYOC lifecycle phase."),
		"provider_instance_id": byokOutput("Instance ID at the upstream cloud provider."),
		"ipv4":                 byokOutput("Primary IPv4 address, when available."),
		"ipv6":                 byokOutput("Primary IPv6 address, when available."),
		"created_at":           schema.Int64Attribute{Computed: true, Description: "Unix timestamp of server creation, as returned by the API."},
	}
	addByokAccess(attributes, false, false, false)
	resp.Schema = schema.Schema{Description: "Provision a server in a customer provider account and manage its power state.", Attributes: attributes}
}

func (r *byokServerResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan, config, state byokServerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	creating := req.State.Raw.IsNull()
	if !creating {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if creating && plan.SSHPublicKeys.IsNull() && plan.Password.IsNull() {
		resp.Diagnostics.AddError("Initial server access required", "Configure ssh_public_keys or password when creating a BYOC server.")
	}
	fresh := !creating && (plan.ID.IsUnknown() || byokServerCreateInputsChanged(plan, state))
	plan.CreationToken = creationToken(ctx, config.CreationToken, plan.CreationToken, resp.Private, creating, fresh, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.client == nil && (config.Cloud.ValueString() != "" || config.Pool.ValueString() != "") {
		resp.Diagnostics.AddError("Provider is not configured", "Resolving cloud or pool needs the PoolFuse API client.")
		return
	}
	credentialID, ok := planCredentialID(ctx, r.client, plan.CredentialID, !plan.CredentialID.IsNull(),
		byokServerSelectors(&config), !config.CredentialID.IsNull(), !config.Cloud.IsNull() || !config.Pool.IsNull(), creating, &resp.Diagnostics)
	if !ok {
		return
	}
	plan.CredentialID = credentialID
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func byokServerSelectors(m *byokServerModel) credentialSelectors {
	return credentialSelectors{CredentialID: m.CredentialID.ValueString(), Cloud: m.Cloud.ValueString(), Pool: m.Pool.ValueString()}
}

// byokServerCreateInputsChanged reports whether the plan replaces the server.
// The API replays one server per creation token, so a replacement must name a
// fresh token instead of returning the object being replaced.
func byokServerCreateInputsChanged(plan, state byokServerModel) bool {
	return !plan.CredentialID.Equal(state.CredentialID) || !plan.Hostname.Equal(state.Hostname) ||
		!plan.Region.Equal(state.Region) || !plan.PlanID.Equal(state.PlanID) || !plan.ImageID.Equal(state.ImageID) ||
		!plan.VolumeIDs.Equal(state.VolumeIDs) ||
		(!plan.SSHPublicKeys.IsNull() && !plan.SSHPublicKeys.Equal(state.SSHPublicKeys)) ||
		(!plan.Password.IsNull() && !plan.Password.Equal(state.Password))
}

func (r *byokServerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config byokServerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if req.Config.Schema != nil {
		resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	plan.CreationToken = creationTokenForCreate(ctx, plan.CreationToken, resp.Private, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !byokCreationTokenPattern.MatchString(plan.CreationToken.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("creation_token"), "Creation token is invalid",
			"The provider generates this token; set it only for backwards compatibility, using 8 to 128 letters, digits, or . _ : -.")
		return
	}
	credentialID := plan.CredentialID.ValueString()
	if plan.CredentialID.IsUnknown() || credentialID == "" {
		resolved, err := applyCredentialID(ctx, r.client, byokServerSelectors(&plan))
		if err != nil {
			resp.Diagnostics.AddError("Could not resolve the BYOC connection", err.Error())
			return
		}
		credentialID = resolved
		plan.CredentialID = types.StringValue(resolved)
	}
	// The server API derives one resource ID from the idempotency key and refuses a reused key
	// with a 409 that carries no resource ID, so a generation walk cannot discover the prior
	// server safely. Keep the token stable for retries; a deliberate recreation needs a new token.
	spec := client.ByokServerSpec{
		CredentialID: credentialID, Hostname: plan.Hostname.ValueString(),
		Region: plan.Region.ValueString(), PlanID: plan.PlanID.ValueString(), ImageID: plan.ImageID.ValueString(),
		ByokAccess: plan.access(ctx, &resp.Diagnostics),
	}
	if !plan.Labels.IsNull() && !plan.Labels.IsUnknown() {
		resp.Diagnostics.Append(plan.Labels.ElementsAs(ctx, &spec.Labels, false)...)
	}
	if !plan.VolumeIDs.IsNull() {
		resp.Diagnostics.Append(plan.VolumeIDs.ElementsAs(ctx, &spec.VolumeIDs, false)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	identity, err := json.Marshal(spec)
	if err != nil {
		resp.Diagnostics.AddError("Could not encode server creation", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	key := r.client.WriteKey("create-byok-server", plan.CreationToken.ValueString(), string(identity))
	receipt, err := r.client.CreateByokServer(ctx, spec, key)
	if err != nil {
		detail := err.Error()
		var api *client.APIError
		if idempotencyPayloadMismatch(err) {
			detail = creationConflictDetail(ctx, err, isSetString(config.CreationToken), resp.Private, &resp.Diagnostics)
		} else if errors.As(err, &api) && api.Status == http.StatusConflict && strings.Contains(api.Detail, "Cannot provision") {
			detail += ". The creation_token was already used by an earlier server; set a fresh creation_token to recreate it"
		}
		resp.Diagnostics.AddError("Could not create BYOC server", detail)
		return
	}
	server, err := r.client.WaitByokServer(ctx, receipt.ID, "running", receipt.OperationID)
	if err == nil && plan.DesiredPower.ValueString() == "stopped" {
		server, err = r.setPower(ctx, server, "stopped")
	}
	server.ID = receipt.ID
	plannedLabels := plan.Labels
	plan.refresh(server)
	if server.Labels == nil && !plannedLabels.IsNull() && !plannedLabels.IsUnknown() && len(plannedLabels.Elements()) > 0 {
		// The create response carried no metadata: keep the labels actually sent.
		plan.Labels = plannedLabels
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if err != nil {
		// The server exists; an error here would taint it and replace a live,
		// billable server on the next apply. Keep it in state and refresh later.
		resp.Diagnostics.AddAttributeWarning(path.Root("phase"), "BYOC server "+receipt.ID+" accepted but did not reach the desired power state",
			fmt.Sprintf("The API accepted server %s, so it is recorded in Terraform state. Run terraform plan again to refresh it. %v", receipt.ID, err))
	}
}

func (r *byokServerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state byokServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.CreationToken = keepCreationToken(ctx, state.CreationToken, req.Private, &resp.Diagnostics)
	server, err := r.client.GetByokServer(ctx, state.ID.ValueString())
	switch {
	case client.IsNotFound(err) || server.Phase == "terminated":
		resp.State.RemoveResource(ctx)
	case err != nil:
		resp.Diagnostics.AddError("Could not read BYOC server", err.Error())
	default:
		state.refresh(server)
		switch server.Phase {
		case "running", "stopped":
			state.DesiredPower = types.StringValue(server.Phase)
		default:
			if state.DesiredPower.IsNull() {
				state.DesiredPower = types.StringValue("running")
			}
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}
}

func (r *byokServerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan byokServerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	server, err := r.client.GetByokServer(ctx, plan.ID.ValueString())
	if err == nil {
		server, err = r.applyLabels(ctx, plan, server)
	}
	if err == nil {
		server, err = r.setPower(ctx, server, plan.DesiredPower.ValueString())
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not update BYOC server", err.Error())
		return
	}
	plan.refresh(server)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// applyLabels updates labels in place. The API accepts a label change on an idle
// server without recreating it (POST /v1/byok/servers/:id/labels), so a
// label-only change must never destroy a running server. The route refuses a
// server that is still applying a transition, so that case is retried for a
// bounded window before the apply fails with an actionable message.
func (r *byokServerResource) applyLabels(ctx context.Context, plan byokServerModel, server client.ByokServer) (client.ByokServer, error) {
	if plan.Labels.IsNull() || plan.Labels.IsUnknown() {
		return server, nil
	}
	desired := make(map[string]string)
	if diags := plan.Labels.ElementsAs(ctx, &desired, false); diags.HasError() {
		return server, errors.New("could not read configured labels")
	}
	if maps.Equal(server.Labels, desired) {
		return server, nil
	}
	deadline := time.Now().Add(labelRetryWindow)
	for attempt := 0; ; attempt++ {
		nonce := fmt.Sprintf("%d-%d", time.Now().UnixNano(), attempt)
		updated, err := r.client.SetByokServerLabelsWithNonce(ctx, server.ID, desired, nonce)
		if err == nil {
			return updated, nil
		}
		if !serverApplying(err) {
			return server, err
		}
		if time.Now().After(deadline) {
			return server, fmt.Errorf("BYOC server %s was still applying a transition after %s; re-run apply once it is idle: %w", server.ID, labelRetryWindow, err)
		}
		if waitErr := waitContext(ctx, labelRetryStep); waitErr != nil {
			return server, waitErr
		}
	}
}

// Bounds for the label retry; variables so tests can shorten them.
var (
	labelRetryWindow = 60 * time.Second
	labelRetryStep   = 3 * time.Second
)

// serverApplying recognizes the route's refusal while a transition runs
// (src/modules/byok/routes.ts: "BYOC server is not idle and active").
func serverApplying(err error) bool {
	var api *client.APIError
	if !errors.As(err, &api) || api.Status != http.StatusConflict {
		return false
	}
	detail := strings.ToLower(api.Detail)
	return strings.Contains(detail, "not idle") || strings.Contains(detail, "applying")
}

func waitContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (r *byokServerResource) setPower(ctx context.Context, server client.ByokServer, phase string) (client.ByokServer, error) {
	if server.Phase == phase {
		return server, nil
	}
	action := "start"
	if phase == "stopped" {
		action = "stop"
	}
	opID := server.OperationID
	if server.Action != action || !byokServerInProgress(server.Phase) {
		key := r.client.WriteKey("byok-server-action", server.ID, action, opID)
		receipt, err := r.client.ByokServerAction(ctx, server.ID, action, key)
		if err != nil {
			return server, err
		}
		opID = receipt.OperationID
	}
	last, err := r.client.WaitByokServer(ctx, server.ID, phase, opID)
	if last.ID == "" {
		return server, err
	}
	return last, err
}

func (r *byokServerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state byokServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	id := state.ID.ValueString()
	server, err := r.client.GetByokServer(ctx, id)
	if client.IsNotFound(err) || server.Phase == "terminated" {
		return
	}
	if err == nil {
		err = r.terminate(ctx, server)
	}
	if err != nil {
		// Name the server: a refused termination may leave a billable VM behind.
		resp.Diagnostics.AddError("Could not terminate BYOC server "+id, err.Error())
	}
}

func (r *byokServerResource) terminate(ctx context.Context, server client.ByokServer) error {
	opID := server.OperationID
	if server.Action != "terminate" || !byokServerInProgress(server.Phase) {
		key := r.client.WriteKey("byok-server-action", server.ID, "terminate", opID)
		receipt, err := r.client.ByokServerAction(ctx, server.ID, "terminate", key)
		if client.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		opID = receipt.OperationID
	}
	_, err := r.client.WaitByokServer(ctx, server.ID, "terminated", opID)
	return err
}

func byokServerInProgress(phase string) bool {
	switch phase {
	case "running", "stopped", "terminated", "failed", "error", "unknown":
		return false
	default:
		return true
	}
}

func (r *byokServerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (m *byokServerModel) refresh(server client.ByokServer) {
	priorLabels := m.Labels
	m.ID = types.StringValue(server.ID)
	m.Phase = nullableString(server.Phase)
	m.CreatedAt = types.Int64PointerValue(server.CreatedAt)
	m.Labels = labelsForState(priorLabels, server.Labels)
	m.ProviderInstanceID = types.StringNull()
	if server.Instance != nil {
		m.ProviderInstanceID = nullableString(server.Instance.ProviderInstanceID)
	}
	m.IPv4, m.IPv6 = nullableString(server.Address(4)), nullableString(server.Address(6))
	// Populate placement values for import. The API may normalize configured values.
	for field, value := range map[*types.String]string{
		&m.CredentialID: server.CredentialID, &m.Hostname: server.Hostname,
		&m.Region: server.Region, &m.PlanID: server.PlanID, &m.ImageID: server.ImageID,
	} {
		if field.IsNull() || field.IsUnknown() {
			*field = nullableString(value)
		}
	}
}
