package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

const defaultTimeout = 600 * time.Second

type serverResource struct {
	client *client.Client
}

type serverModel struct {
	ID                  types.String `tfsdk:"id"`
	Provider            types.String `tfsdk:"provider_key"`
	Plan                types.String `tfsdk:"plan"`
	Location            types.String `tfsdk:"location"`
	Image               types.String `tfsdk:"image"`
	Hostname            types.String `tfsdk:"hostname"`
	SSHKeyIDs           types.Set    `tfsdk:"ssh_key_ids"`
	Labels              types.Map    `tfsdk:"labels"`
	CreationToken       types.String `tfsdk:"creation_token"`
	AcceptQuote         types.Bool   `tfsdk:"accept_quote"`
	ExpectedFingerprint types.String `tfsdk:"expected_quote_fingerprint"`
	Settlement          types.Int64  `tfsdk:"confirm_traffic_settlement_micros"`
	CreateTimeout       types.Int64  `tfsdk:"create_timeout_seconds"`
	DeleteTimeout       types.Int64  `tfsdk:"delete_timeout_seconds"`

	Status         types.String `tfsdk:"status"`
	PowerState     types.String `tfsdk:"power_state"`
	IPv4           types.String `tfsdk:"ipv4"`
	IPv6           types.String `tfsdk:"ipv6"`
	QuoteHash      types.String `tfsdk:"quote_fingerprint"`
	HourlyPrice    types.Int64  `tfsdk:"quoted_hourly_price_micros"`
	MonthlyCompute types.Int64  `tfsdk:"quoted_monthly_compute_micros"`
	QuoteCurrency  types.String `tfsdk:"quoted_currency"`
	Traffic        types.String `tfsdk:"quoted_traffic_terms_json"`
	TrafficHold    types.Int64  `tfsdk:"quoted_traffic_hold_micros"`
	MinimumHours   types.Int64  `tfsdk:"quoted_minimum_billed_hours"`
	MinimumCharge  types.Int64  `tfsdk:"quoted_minimum_charge_micros"`
	TermsVersion   types.String `tfsdk:"quoted_terms_version"`
	TermsDigest    types.String `tfsdk:"quoted_terms_digest"`
	TermsURL       types.String `tfsdk:"quoted_terms_url"`
	ProviderAUP    types.String `tfsdk:"quoted_provider_aup_url"`
}

var (
	_ resource.ResourceWithConfigure   = (*serverResource)(nil)
	_ resource.ResourceWithImportState = (*serverResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*serverResource)(nil)

	hostnamePattern    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
	tokenPattern       = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	fingerprintPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func newServer() resource.Resource { return &serverResource{} }

func (r *serverResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_server"
}

func (r *serverResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configuredClient(req.ProviderData, &resp.Diagnostics)
}

func configuredClient(data any, diags *diag.Diagnostics) *client.Client {
	if data == nil {
		return nil
	}
	c, ok := data.(*client.Client)
	if !ok {
		diags.AddError("Unexpected provider configuration", "The PoolFuse API client is unavailable.")
	}
	return c
}

func (r *serverResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replacement := func(description string) schema.StringAttribute {
		return schema.StringAttribute{
			Required: true, Description: description,
			Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		}
	}
	hostname := replacement("Server hostname.")
	hostname.Validators = []validator.String{
		stringvalidator.LengthBetween(3, 64),
		stringvalidator.RegexMatches(hostnamePattern, "Use lowercase letters, digits, hyphens, and dots in a valid hostname."),
	}
	timeout := func(description string) schema.Int64Attribute {
		return schema.Int64Attribute{
			Optional: true, Description: description,
			Validators: []validator.Int64{int64validator.Between(1, 86400)},
		}
	}
	computed := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, Description: description}
	}
	computedInt := func(description string) schema.Int64Attribute {
		return schema.Int64Attribute{Computed: true, Description: description}
	}
	resp.Schema = schema.Schema{
		Description: "Provision a paid PoolFuse server from an explicitly accepted commercial quote.",
		Attributes: map[string]schema.Attribute{
			"id":           computed("Server resource ID."),
			"provider_key": replacement("Upstream provider key, as returned by the plans catalog."),
			"plan":         replacement("Upstream plan ID, as returned by the plans catalog."),
			"location":     replacement("Canonical location code."),
			"image":        replacement("Canonical image code or an unambiguous distribution-version alias."),
			"hostname":     hostname,
			"ssh_key_ids": schema.SetAttribute{
				Required: true, ElementType: types.StringType,
				Description:   "Registered SSH key IDs (1 to 10 required; the API has no keyless mode for managed servers).",
				Validators:    []validator.Set{setvalidator.SizeBetween(1, 10), setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
				PlanModifiers: []planmodifier.Set{setplanmodifier.RequiresReplace()},
			},
			"labels": schema.MapAttribute{
				Optional: true, Computed: true, ElementType: types.StringType,
				Description: "Server labels. An empty map removes all labels. Omitting the attribute leaves labels unmanaged.",
			},
			"creation_token": schema.StringAttribute{
				Optional: true, Computed: true, Description: "Optional override for the creation token. The provider generates a lowercase UUID v4 and keeps it in Terraform private state, so it never has to be written in HCL. When set, keep it unchanged across retries.",
				Validators:    []validator.String{stringvalidator.RegexMatches(tokenPattern, "Use a lowercase UUID v4.")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
			},
			"accept_quote": schema.BoolAttribute{
				Optional: true, Description: "Set to true to authorize creation at the planned commercial terms.",
			},
			"expected_quote_fingerprint": schema.StringAttribute{
				Optional: true, Description: "Pin the 64-character fingerprint from a previous plan. Required to create when placement was unknown at planning.",
				Validators: []validator.String{stringvalidator.RegexMatches(fingerprintPattern, "Use a lowercase SHA-256 hexadecimal fingerprint.")},
			},
			"confirm_traffic_settlement_micros": schema.Int64Attribute{
				Optional: true, Description: "Explicitly approved traffic settlement estimate in micro-USD. The final reading determines the charge.",
				Validators: []validator.Int64{int64validator.AtLeast(0)},
			},
			"create_timeout_seconds":        timeout("Seconds to wait for provisioning and initial labels. Defaults to 600."),
			"delete_timeout_seconds":        timeout("Seconds to wait for provider-confirmed deletion. Defaults to 600."),
			"status":                        computed("Current lifecycle phase."),
			"power_state":                   computed("Power state reported by the API when available."),
			"ipv4":                          computed("Primary IPv4 address when available."),
			"ipv6":                          computed("Preferred IPv6 address when available."),
			"quote_fingerprint":             computed("Fingerprint binding the quote to its placement and API credential ID."),
			"quoted_hourly_price_micros":    computedInt("Quoted hourly price in millionths of quoted_currency."),
			"quoted_monthly_compute_micros": computedInt("Quoted monthly compute maximum in millionths of quoted_currency when supplied. Traffic is separate."),
			"quoted_currency":               computed("ISO currency code for the quote."),
			"quoted_traffic_terms_json":     computed("Quoted included traffic, proration, overage price and policy options as JSON."),
			"quoted_traffic_hold_micros":    computedInt("Quoted wallet hold for traffic, in millionths of quoted_currency."),
			"quoted_minimum_billed_hours":   computedInt("Quoted minimum billable hours when supplied."),
			"quoted_minimum_charge_micros":  computedInt("Quoted minimum charge in millionths of quoted_currency when supplied."),
			"quoted_terms_version":          computed("Quoted terms version."),
			"quoted_terms_digest":           computed("Quoted terms digest."),
			"quoted_terms_url":              computed("URL of the quoted terms."),
			"quoted_provider_aup_url":       computed("URL of the quoted provider acceptable use policy."),
		},
	}
}

func (r *serverResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.client == nil {
		return
	}
	var plan, state, config serverModel
	var configuredKeys types.Set
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("ssh_key_ids"), &configuredKeys)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	creating := req.State.Raw.IsNull()
	tokenChanged := !creating && !config.CreationToken.IsNull() && !config.CreationToken.Equal(state.CreationToken)
	replacing := !creating && (plan.ID.IsUnknown() || plan.requiresNewServer(state, !configuredKeys.IsNull()) || tokenChanged)
	plan.CreationToken = creationToken(ctx, config.CreationToken, plan.CreationToken, resp.Private, creating, replacing, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !creating && !replacing {
		plan.keepQuote(state)
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
		return
	}
	if !plan.AcceptQuote.ValueBool() {
		resp.Diagnostics.AddAttributeWarning(path.Root("accept_quote"), "Quote approval required for apply",
			"Review the quoted price, traffic and policies, then set accept_quote to true to authorize provisioning.")
	}
	if !plan.placementKnown() {
		return
	}
	q, err := r.client.Quote(ctx, plan.placement())
	if err != nil {
		resp.Diagnostics.AddError("Could not quote PoolFuse server", err.Error())
		return
	}
	if want := plan.ExpectedFingerprint.ValueString(); want != "" && want != q.Fingerprint {
		resp.Diagnostics.AddAttributeError(path.Root("expected_quote_fingerprint"), "Commercial quote changed",
			fmt.Sprintf("The current quote fingerprint is %s. Review the current terms before approving it.", q.Fingerprint))
		return
	}
	if previous := plan.QuoteHash.ValueString(); previous != "" && previous != q.Fingerprint {
		resp.Diagnostics.AddError("Commercial quote changed", "Run a fresh plan and review the current commercial terms before applying.")
		return
	}
	plan.setQuote(q)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func (r *serverResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if req.Config.Schema != nil {
		resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.AcceptQuote.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("accept_quote"), "Quote approval required",
			"Review the quoted price, traffic and policies in a plan and set accept_quote to true before creating the server.")
		return
	}
	plan.CreationToken = creationTokenForCreate(ctx, plan.CreationToken, resp.Private, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !tokenPattern.MatchString(plan.CreationToken.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("creation_token"), "Creation token is invalid",
			"The provider generates a lowercase UUID v4; set it only for backwards compatibility.")
		return
	}

	want := plan.QuoteHash.ValueString()
	if want == "" {
		want = plan.ExpectedFingerprint.ValueString()
	}
	if want == "" {
		resp.Diagnostics.AddError("Commercial quote was unavailable during planning",
			"Plan with known placement or set expected_quote_fingerprint to the fingerprint of reviewed terms.")
		return
	}
	spec := client.ServerSpec{Placement: plan.placement(), Hostname: plan.Hostname.ValueString()}
	if !plan.SSHKeyIDs.IsNull() && !plan.SSHKeyIDs.IsUnknown() {
		resp.Diagnostics.Append(plan.SSHKeyIDs.ElementsAs(ctx, &spec.SSHKeyIDs, false)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	slices.Sort(spec.SSHKeyIDs)
	identity, err := json.Marshal(spec)
	if err != nil {
		resp.Diagnostics.AddError("Could not encode server creation", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeoutValue(plan.CreateTimeout))
	defer cancel()
	fresh, err := r.client.Quote(ctx, spec.Placement)
	if err != nil {
		resp.Diagnostics.AddError("Could not refresh the commercial quote", err.Error())
		return
	}
	if fresh.Fingerprint != want || (plan.ExpectedFingerprint.ValueString() != "" && plan.ExpectedFingerprint.ValueString() != want) {
		resp.Diagnostics.AddError("Commercial quote changed", "Provisioning was withheld. Run a fresh plan and review the current commercial terms before applying.")
		return
	}
	key := r.client.WriteKey("create-server", plan.CreationToken.ValueString(), string(identity))
	receipt, err := r.client.CreateServer(ctx, spec, fresh, key)
	if err != nil {
		detail := err.Error()
		var api *client.APIError
		if idempotencyPayloadMismatch(err) {
			detail = creationConflictDetail(ctx, err, isSetString(config.CreationToken), resp.Private, &resp.Diagnostics)
		} else if !client.OutcomeUnknown(err) && !isSetString(config.CreationToken) && errors.As(err, &api) &&
			(api.Status == http.StatusBadRequest || api.Status == http.StatusPaymentRequired ||
				api.Status == http.StatusForbidden || api.Status == http.StatusUnprocessableEntity) {
			// Definitive 4xx created nothing; clear the auto-generated token so a
			// retry after fixing the precondition (e.g. wallet top-up) does not
			// replay the cached 4xx for 24h.
			clearCreationToken(ctx, resp.Private, &resp.Diagnostics)
		}
		resp.Diagnostics.AddError("Could not provision PoolFuse server", detail)
		return
	}

	plan.ID = types.StringValue(receipt.ResourceID)
	plan.setQuote(fresh)
	result, err := r.client.WaitReady(ctx, receipt.ResourceID)
	if err == nil {
		result, err = r.applyLabels(ctx, plan, result)
	}
	if result.ID == "" {
		result.ID = receipt.ResourceID
	}
	plan.readRemote(ctx, result, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if err != nil {
		resp.Diagnostics.AddError("Server accepted but provisioning did not finish",
			fmt.Sprintf("Server ID %s, idempotency key %s. Reconcile this server before retrying. %v", receipt.ResourceID, key, err))
	}
}

func (r *serverResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	state.CreationToken = keepCreationToken(ctx, state.CreationToken, req.Private, &resp.Diagnostics)
	remote, err := r.client.GetServer(ctx, id, true)
	if client.IsNotFound(err) {
		// IsNotFound is true only for the API's typed resource-not-found
		// envelope (JSON, 404, code not_found, not the router's "Route not
		// found"), so the row was purged or this is a different tenant. A proxy
		// HTML 404 or the router miss stays an error and keeps state. Removal is
		// required by DECISIONS section 3, but a wrong api_key_id is
		// indistinguishable from a purge, so say so instead of dropping the id
		// silently.
		resp.Diagnostics.AddWarning("Server "+id+" removed from state",
			"The API returns 404 for this server in the configured tenant. If api_key_id points at a different organization, this is a different tenant and the server may still be running and billing there.")
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not read PoolFuse server", err.Error())
		return
	}
	if remote.ProviderConfirmedAt != nil {
		resp.State.RemoveResource(ctx)
		return
	}
	if remote.DeletionAcceptedAt != nil && state.Provider.IsNull() {
		resp.Diagnostics.AddError("Cannot import a server being deleted", "The API provides only termination status for this server.")
		return
	}
	state.readRemote(ctx, remote, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *serverResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeoutValue(plan.CreateTimeout))
	defer cancel()
	remote, err := r.client.GetServer(ctx, state.ID.ValueString(), false)
	if err == nil {
		remote, err = r.applyLabels(ctx, plan, remote)
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not update PoolFuse server", err.Error())
		return
	}
	plan.keepQuote(state)
	plan.readRemote(ctx, remote, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *serverResource) applyLabels(ctx context.Context, plan serverModel, remote client.Resource) (client.Resource, error) {
	if plan.Labels.IsNull() || plan.Labels.IsUnknown() {
		return remote, nil
	}
	desired := make(map[string]string)
	diags := plan.Labels.ElementsAs(ctx, &desired, false)
	if diags.HasError() {
		return remote, errors.New("could not read configured labels")
	}
	if maps.Equal(remote.Labels, desired) {
		return remote, nil
	}
	updated, err := r.client.SetLabels(ctx, remote.ID, remote.Version, desired)
	if err != nil {
		return remote, err
	}
	return updated, nil
}

func (r *serverResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeoutValue(state.DeleteTimeout))
	defer cancel()
	err := r.client.DeleteServer(ctx, state.ID.ValueString(), state.Settlement.ValueInt64Pointer())
	if err == nil {
		return
	}
	var api *client.APIError
	if errors.As(err, &api) && api.Code == "traffic_settlement_confirmation_required" && api.Settlement != nil {
		resp.Diagnostics.AddError("Traffic settlement approval required",
			fmt.Sprintf("The API estimates %d micro-USD. Review the estimate, apply confirm_traffic_settlement_micros while the resource is still configured, then run destroy again. The final reading determines the charge. %s", *api.Settlement, api))
		return
	}
	// Name the server: a failed destroy may have left a billable machine behind.
	resp.Diagnostics.AddError("Could not verify PoolFuse server deletion for "+state.ID.ValueString(), err.Error())
}

func (r *serverResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (m serverModel) placement() client.Placement {
	return client.Placement{Provider: m.Provider.ValueString(), Plan: m.Plan.ValueString(),
		Location: m.Location.ValueString(), Image: m.Image.ValueString()}
}

func (m serverModel) placementKnown() bool {
	for _, value := range []types.String{m.Provider, m.Plan, m.Location, m.Image} {
		if value.IsNull() || value.IsUnknown() {
			return false
		}
	}
	return true
}

func (m serverModel) requiresNewServer(state serverModel, keysConfigured bool) bool {
	return !m.Provider.Equal(state.Provider) || !m.Plan.Equal(state.Plan) ||
		!m.Location.Equal(state.Location) || !m.Image.Equal(state.Image) ||
		!m.Hostname.Equal(state.Hostname) ||
		(keysConfigured && !m.SSHKeyIDs.Equal(state.SSHKeyIDs))
}

func (m *serverModel) readRemote(ctx context.Context, remote client.Resource, diags *diag.Diagnostics) {
	m.ID = types.StringValue(remote.ID)
	m.Status = nullableString(remote.LifecyclePhase())
	if remote.DeletionAcceptedAt != nil {
		return
	}
	m.PowerState = nullableString(remote.Status.PowerState)
	m.IPv4 = nullableString(remote.Address(4))
	m.IPv6 = nullableString(remote.Address(6))
	if remote.Labels == nil {
		remote.Labels = map[string]string{}
	}
	labels, ds := types.MapValueFrom(ctx, types.StringType, remote.Labels)
	diags.Append(ds...)
	m.Labels = labels

	for field, value := range map[*types.String]string{
		&m.Provider: remote.Spec.Provider, &m.Plan: remote.Spec.Plan, &m.Location: remote.Spec.Location,
		&m.Image: remote.Spec.Image, &m.Hostname: remote.Spec.Hostname,
	} {
		if field.IsNull() || field.IsUnknown() {
			*field = nullableString(value)
		}
	}
	if m.SSHKeyIDs.IsNull() || m.SSHKeyIDs.IsUnknown() {
		values := make([]attr.Value, 0, len(remote.Spec.SSHKeyIDs))
		for _, id := range remote.Spec.SSHKeyIDs {
			values = append(values, types.StringValue(id))
		}
		keys, ds := types.SetValue(types.StringType, values)
		diags.Append(ds...)
		m.SSHKeyIDs = keys
	}
}

func (m *serverModel) setQuote(q client.Quote) {
	m.QuoteHash = types.StringValue(q.Fingerprint)
	m.HourlyPrice = types.Int64Value(q.HourlyPrice)
	m.MonthlyCompute = types.Int64PointerValue(q.MonthlyCompute)
	m.QuoteCurrency = types.StringValue(q.Currency)
	m.Traffic = types.StringValue(string(q.Traffic))
	m.TrafficHold = types.Int64PointerValue(q.TrafficHold)
	m.MinimumHours = types.Int64PointerValue(q.MinimumHours)
	m.MinimumCharge = types.Int64PointerValue(q.MinimumCharge)
	m.TermsVersion = types.StringValue(q.Terms.Version)
	m.TermsDigest = types.StringValue(q.Terms.Digest)
	m.TermsURL = types.StringValue(q.Terms.URL)
	m.ProviderAUP = types.StringValue(q.ProviderAUP.URL)
}

func (m *serverModel) keepQuote(old serverModel) {
	m.QuoteHash, m.HourlyPrice, m.QuoteCurrency = old.QuoteHash, old.HourlyPrice, old.QuoteCurrency
	m.MonthlyCompute = old.MonthlyCompute
	m.Traffic, m.TrafficHold = old.Traffic, old.TrafficHold
	m.MinimumHours, m.MinimumCharge = old.MinimumHours, old.MinimumCharge
	m.TermsVersion, m.TermsDigest, m.TermsURL = old.TermsVersion, old.TermsDigest, old.TermsURL
	m.ProviderAUP = old.ProviderAUP
}

func nullableString(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

func timeoutValue(seconds types.Int64) time.Duration {
	if seconds.IsNull() || seconds.IsUnknown() {
		return defaultTimeout
	}
	return time.Duration(seconds.ValueInt64()) * time.Second
}

func decimal(value types.Int64) string {
	return strconv.FormatInt(value.ValueInt64(), 10)
}
