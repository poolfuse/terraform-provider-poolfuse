package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

type byokLeaseResource struct{ client *client.Client }

type byokLeaseModel struct {
	byokAccessModel
	ID            types.String `tfsdk:"id"`
	CreationToken types.String `tfsdk:"creation_token"`
	CredentialID  types.String `tfsdk:"credential_id"`
	Cloud         types.String `tfsdk:"cloud"`
	Pool          types.String `tfsdk:"pool"`

	// Native-name aliases, matching hcloud_server and digitalocean_droplet.
	Name       types.String `tfsdk:"name"`
	ServerType types.String `tfsdk:"server_type"`
	Size       types.String `tfsdk:"size"`
	Plan       types.String `tfsdk:"plan"`
	Image      types.String `tfsdk:"image"`
	Location   types.String `tfsdk:"location"`
	SSHKeys    types.List   `tfsdk:"ssh_keys"`
	TTL        types.String `tfsdk:"ttl"`

	PlanID     types.String `tfsdk:"plan_id"`
	PlanSlug   types.String `tfsdk:"plan_slug"`
	Region     types.String `tfsdk:"region"`
	ImageID    types.String `tfsdk:"image_id"`
	ImageSlug  types.String `tfsdk:"image_slug"`
	TTLSeconds types.Int64  `tfsdk:"ttl_seconds"`
	MaxUSD     types.String `tfsdk:"max_usd"`
	Hostname   types.String `tfsdk:"hostname"`
	UserData   types.String `tfsdk:"user_data"`
	Labels     types.Map    `tfsdk:"labels"`

	ProviderKey      types.String `tfsdk:"provider_key"`
	State            types.String `tfsdk:"state"`
	ServerID         types.String `tfsdk:"server_id"`
	IPv4             types.String `tfsdk:"ipv4"`
	IPv6             types.String `tfsdk:"ipv6"`
	ExpiresAt        types.String `tfsdk:"expires_at"`
	AbsenceConfirmed types.Bool   `tfsdk:"absence_confirmed"`
	HourlyUSD        types.String `tfsdk:"hourly_usd"`
	ReservedUSD      types.String `tfsdk:"reserved_usd"`
	ConsumedUSD      types.String `tfsdk:"consumed_usd"`
}

func newByokLease() resource.Resource { return &byokLeaseResource{} }

func (r *byokLeaseResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_byok_lease"
}

func (r *byokLeaseResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configuredClient(req.ProviderData, &resp.Diagnostics)
}

func (r *byokLeaseResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	// canonical attributes accept an alias, so they are computed when the alias
	// is the only configured spelling.
	canonical := func(description string, validators ...validator.String) schema.StringAttribute {
		return schema.StringAttribute{
			Optional: true, Computed: true, Description: description,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
			Validators:    validators,
		}
	}
	alias := func(description string, validators ...validator.String) schema.StringAttribute {
		return schema.StringAttribute{
			Optional: true, Description: description,
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			Validators:    validators,
		}
	}
	placement := stringvalidator.LengthBetween(1, 128)
	attributes := map[string]schema.Attribute{
		"id": byokID(),
		"creation_token": schema.StringAttribute{
			Optional: true, Computed: true, Description: "Optional override for the creation token. The provider generates one and keeps it in Terraform private state, so it never has to be written in HCL; leave it unset if you plan to replace the lease, because a pinned token replays the lease it already names. When set, keep it unchanged across retries: it seeds the idempotency keys. Use 8–128 letters, digits, or . _ : -.",
			Validators:    []validator.String{byokCreationToken},
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
		},
		"credential_id": schema.StringAttribute{
			Optional: true, Computed: true,
			Description:   "ID of a lease-capable BYOC connection. Omit it and set cloud or pool to resolve one of the tenant's validated connections.",
			Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
		},
		"cloud": alias(`Provider key whose only validated BYOC connection is used, for example "hetzner" or "digitalocean". More than one matching connection is an error; pin one with credential_id or pool.`, stringvalidator.LengthBetween(1, 64)),
		"pool":  alias(`Label of the BYOC connection to use, optionally narrowed by cloud. More than one matching connection is an error.`, stringvalidator.LengthBetween(1, 64)),

		"name":        alias("Native alias for hostname (hcloud_server name, digitalocean_droplet name). Conflicts with hostname.", byokHostname),
		"server_type": alias("Native alias for plan_id (hcloud_server server_type). Accepts the provider's plan slug as-is, for example cpx22.", placement),
		"size":        alias("Native alias for plan_id (digitalocean_droplet size). Accepts the provider's plan slug as-is, for example s-2vcpu-4gb.", placement),
		"plan":        alias("Native alias for plan_id. Accepts the provider's plan slug as-is, for example t3.medium, e2-standard-2 or DEV1-S.", placement),
		"image":       alias("Native alias for image_id. Accepts the provider's image slug as-is.", stringvalidator.LengthBetween(1, 256)),
		"location":    alias("Native alias for region (hcloud_server location).", placement),
		"ssh_keys": schema.ListAttribute{
			Optional: true, ElementType: types.StringType, Description: "Native alias for ssh_public_keys (hcloud_server and digitalocean_droplet ssh_keys). The API installs the values as SSH public keys.",
			PlanModifiers: []planmodifier.List{leaseAccessReplace()},
			Validators: []validator.List{
				listvalidator.ConflictsWith(path.MatchRoot("password")),
				listvalidator.SizeBetween(1, 10),
				listvalidator.ValueStringsAre(stringvalidator.LengthBetween(16, 8192)),
			},
		},
		"ttl": alias(`Lease lifetime as a duration string, for example "3h", "90m" or "1h30m". Conflicts with ttl_seconds unless both name the same lifetime.`),

		"plan_id":    canonical("Provider plan identifier or catalog plan slug; the API resolves it to the native plan id.", placement),
		"plan_slug":  byokOutput("Human-readable catalog plan slug for the native plan id, when the catalog still has the row."),
		"region":     canonical("Provider region or location identifier.", placement),
		"image_id":   canonical("Image identifier or catalog image slug; the API resolves it to the native image id.", stringvalidator.LengthBetween(1, 256)),
		"image_slug": byokOutput("Human-readable catalog image slug for the native image id, when the catalog still has the row."),
		"ttl_seconds": schema.Int64Attribute{Optional: true, Computed: true, Description: "Lease duration in seconds, between 300 and 2592000 (5 minutes to 30 days). Set ttl instead for a duration string.",
			Validators:    []validator.Int64{int64validator.Between(leaseMinTTLSeconds, leaseMaxTTLSeconds)},
			PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown(), int64planmodifier.RequiresReplace()}},
		"max_usd": schema.StringAttribute{
			// Computed as well as Optional: the create may omit the ceiling and
			// let the API enforce the key budget, and the API then reports the
			// ceiling it applied. Recording that value is the only way the plan
			// after apply (and after an import) stays empty.
			//
			// A configuration that omits the attribute keeps the recorded value
			// because Terraform proposes the prior value for a Computed
			// attribute the configuration does not name. UseStateForUnknown is
			// defence, not the mechanism: the framework rewrites a Computed
			// attribute with a null configuration to unknown on update, and the
			// modifier puts the recorded value back. The amount is create-only,
			// so maxUSDPlanModifier gives it the ordinary ForceNew semantics:
			// a different amount, and any amount Terraform cannot know before
			// apply, plans a replacement, and the plan says so.
			Optional: true, Computed: true,
			Description: "Per-lease USD ceiling. Omit it to use the key's enforced budget, which the API then reports as this attribute; a key without a budget requires this value. " +
				"A configured amount is recorded as written, even when the API accepts a lower ceiling: the API enforces the smallest of the requested amount, the key's remaining budget and the pool's remaining budget. " +
				"Removing it from an existing lease's configuration keeps the recorded value, because the API accepts max_usd only at creation. " +
				"Changing it to a different amount replaces the lease, because the ceiling is fixed at create; an amount Terraform only learns during apply replaces it too, and the plan shows forces replacement. " +
				"The API returns the accepted ceiling as a canonical decimal, so another spelling of the same amount (\"1\", \"1.0\" and \"1.00\") is the same ceiling: it is recorded as written in place, never a replacement. " +
				"The API keeps the amount at micro-dollar precision (6 decimal places) and drops any finer digits, so an amount with more than 6 decimal places is rejected: use at most 6.",
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), maxUSDPlanModifier{}},
			Validators: []validator.String{
				stringvalidator.RegexMatches(byokUSDDecimalPattern, "Use a decimal string with up to 10 whole digits and 18 fractional digits."),
				byokUSDPrecision{},
			},
		},
		"hostname": canonical("Hostname for the leased server. The provider generates one when omitted. name is a native alias.", byokHostname),
		"user_data": schema.StringAttribute{
			Optional: true, Description: "Cloud-init user data, up to 65536 UTF-8 bytes and subject to the provider limit. Applied once at creation; the read API does not return it.",
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"labels": schema.MapAttribute{
			Optional: true, Computed: true, ElementType: types.StringType,
			Description:   "Labels for the lease. Keys use lowercase letters, digits, underscores or hyphens and cannot start with mcbp; values are at most 63 lowercase letters, digits, underscores or hyphens. Applied once at creation.",
			PlanModifiers: []planmodifier.Map{mapplanmodifier.UseStateForUnknown(), mapplanmodifier.RequiresReplace()},
			Validators:    []validator.Map{mapvalidator.SizeAtMost(10)}},
		"provider_key":      byokOutput("Upstream cloud provider."),
		"state":             byokOutput("Current lease lifecycle state."),
		"server_id":         byokOutput("Server ID associated with the lease."),
		"ipv4":              byokOutput("IPv4 address, when available."),
		"ipv6":              byokOutput("IPv6 address, when available."),
		"expires_at":        byokOutput("Lease expiration timestamp in RFC 3339 format."),
		"absence_confirmed": schema.BoolAttribute{Computed: true, Description: "Whether the upstream provider confirmed the server is absent."},
		"hourly_usd":        byokOutput("Hourly compute tariff in USD as a decimal string."),
		"reserved_usd":      byokOutput("Compute amount reserved in USD as a decimal string."),
		"consumed_usd":      byokOutput("Settled compute consumption in USD as a decimal string, when available."),
	}
	addByokAccess(attributes, false, true, true)
	resp.Schema = schema.Schema{Description: "Provision a time-limited server in a BYOC connection with a bounded compute reservation.", Attributes: attributes}
}

func (r *byokLeaseResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan, config byokLeaseModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if req.Config.Schema != nil {
		resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	creating := req.State.Raw.IsNull()
	replacing := false
	if !creating {
		var state byokLeaseModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
		replacing = plan.ID.IsUnknown() || byokLeaseCreateInputsChanged(plan, state)
	}
	r.planLease(ctx, &plan, config, resp.Private, creating, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if replacing {
		plan.CreationToken = creationToken(ctx, config.CreationToken, plan.CreationToken, resp.Private, false, true, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

// byokLeaseCreateInputsChanged reports whether the plan replaces the lease so
// creationToken mints a fresh token instead of reusing a deposed lease's token.
func byokLeaseCreateInputsChanged(plan, state byokLeaseModel) bool {
	return !plan.CredentialID.Equal(state.CredentialID) ||
		!plan.Region.Equal(state.Region) ||
		!plan.PlanID.Equal(state.PlanID) ||
		!plan.ImageID.Equal(state.ImageID) ||
		!plan.TTLSeconds.Equal(state.TTLSeconds) ||
		!plan.UserData.Equal(state.UserData) ||
		!plan.Labels.Equal(state.Labels) ||
		(!plan.MaxUSD.IsNull() && !plan.MaxUSD.IsUnknown() && !sameUSD(plan.MaxUSD, state.MaxUSD))
}

// planLease normalizes the proposed plan: native aliases, the lifetime, the
// connection selectors and the auto-generated creation token. It is separate
// from ModifyPlan so the normalization can be unit tested without the private
// state type the framework keeps internal.
func (r *byokLeaseResource) planLease(ctx context.Context, plan *byokLeaseModel, config byokLeaseModel, private privateState, creating bool, diags *diag.Diagnostics) {
	plan.Hostname = leaseAlias(plan, &config, "hostname", diags, stringAlias{"name", config.Name})
	plan.PlanID = leaseAlias(plan, &config, "plan_id", diags,
		stringAlias{"server_type", config.ServerType}, stringAlias{"size", config.Size}, stringAlias{"plan", config.Plan})
	plan.ImageID = leaseAlias(plan, &config, "image_id", diags, stringAlias{"image", config.Image})
	plan.Region = leaseAlias(plan, &config, "region", diags, stringAlias{"location", config.Location})

	if err := leaseListAlias(plan, &config, config.SSHKeys); err != nil {
		diags.AddAttributeError(path.Root("ssh_keys"), "Conflicting native attribute aliases", err.Error())
	}
	if err := leaseTTLAlias(plan, &config, creating); err != nil {
		diags.AddAttributeError(path.Root("ttl"), "Invalid lease lifetime", err.Error())
	}
	if !plan.UserData.IsNull() && !plan.UserData.IsUnknown() && len(plan.UserData.ValueString()) > 65536 {
		diags.AddAttributeError(path.Root("user_data"), "User data is too large", fmt.Sprintf("user_data is %d bytes; the API accepts at most 65536.", len(plan.UserData.ValueString())))
	}
	if !plan.Labels.IsNull() && !plan.Labels.IsUnknown() {
		var labels map[string]string
		diags.Append(plan.Labels.ElementsAs(ctx, &labels, false)...)
		if err := leaseLabelProblem(labels); err != nil {
			diags.AddAttributeError(path.Root("labels"), "Invalid lease labels", err.Error())
		}
	} else if !config.Labels.IsNull() && !config.Labels.IsUnknown() {
		var labels map[string]string
		diags.Append(config.Labels.ElementsAs(ctx, &labels, false)...)
		if err := leaseLabelProblem(labels); err != nil {
			diags.AddAttributeError(path.Root("labels"), "Invalid lease labels", err.Error())
		}
	}
	keysConfigured := !config.SSHPublicKeys.IsNull() || !config.SSHKeys.IsNull()
	passwordConfigured := !config.Password.IsNull()
	// Initial access is create-only and the read API never returns it, so the
	// plan carries exactly the access the configuration names. A spelling the
	// configuration omits keeps its recorded value (the read API cannot prove it
	// wrong, and replacing a running, billable server because a create-only
	// value stopped being written down is never right). A configured spelling
	// drops the other one, so a replacement that switches access installs only
	// what is configured instead of both.
	switch {
	case keysConfigured && !passwordConfigured:
		plan.Password = types.StringNull()
	case passwordConfigured && !keysConfigured:
		plan.SSHPublicKeys = types.ListNull(types.StringType)
	default:
		// Neither is configured: an imported lease plans no "known after apply"
		// diff for a value the read API cannot return, and an update leaves the
		// recorded access alone.
		if plan.SSHPublicKeys.IsUnknown() {
			plan.SSHPublicKeys = types.ListNull(types.StringType)
		}
		if plan.Password.IsUnknown() {
			plan.Password = types.StringNull()
		}
	}
	if !creating && plan.Hostname.IsUnknown() && config.Hostname.IsNull() && config.Name.IsNull() {
		// The lease read API does not return the hostname either, so an imported
		// lease must not plan a permanent "known after apply" diff.
		plan.Hostname = types.StringNull()
	}
	if creating {
		if keysConfigured == passwordConfigured {
			diags.AddAttributeError(path.Root("ssh_public_keys"), "Initial server access required",
				"This change creates a new server (replacement), which needs initial access: configure exactly one of ssh_public_keys/ssh_keys or password.")
		}
		// Check the configuration, not the plan: these attributes are
		// Optional+Computed, so an unconfigured spelling arrives as unknown.
		if leaseUnconfigured(config.PlanID, config.ServerType, config.Size, config.Plan) {
			diags.AddAttributeError(path.Root("plan_id"), "Lease plan required", "Set plan_id, or one of server_type, size or plan.")
		}
		if leaseUnconfigured(config.ImageID, config.Image) {
			diags.AddAttributeError(path.Root("image_id"), "Lease image required", "Set image_id, or image.")
		}
		if leaseUnconfigured(config.Region, config.Location) {
			diags.AddAttributeError(path.Root("region"), "Lease location required", "Set region, or location.")
		}
	}
	if diags.HasError() {
		return
	}

	// A lease replacement (even with identical inputs via -replace) clears the
	// stored token in ModifyPlan above; here a non-replacing update keeps it.
	plan.CreationToken = creationToken(ctx, config.CreationToken, plan.CreationToken, private, creating, false, diags)
	if diags.HasError() {
		return
	}
	if r.client == nil && (config.Cloud.ValueString() != "" || config.Pool.ValueString() != "") {
		diags.AddError("Provider is not configured", "Resolving cloud or pool needs the PoolFuse API client.")
		return
	}
	credentialID, ok := planCredentialID(ctx, r.client, plan.CredentialID, !plan.CredentialID.IsNull(),
		leaseSelectors(&config), !config.CredentialID.IsNull(), !config.Cloud.IsNull() || !config.Pool.IsNull(), creating, diags)
	if !ok {
		return
	}
	plan.CredentialID = credentialID
}

func leaseSelectors(m *byokLeaseModel) credentialSelectors {
	return credentialSelectors{CredentialID: m.CredentialID.ValueString(), Cloud: m.Cloud.ValueString(), Pool: m.Pool.ValueString()}
}

// leaseAlias resolves one canonical attribute from its configured value and the
// native spellings, without ever choosing between conflicting values.
func leaseAlias(plan, config *byokLeaseModel, canonical string, diags *diag.Diagnostics, aliases ...stringAlias) types.String {
	configured, planned := canonicalValue(plan, config, canonical)
	chosen, err := pickCanonical(configured, aliases...)
	if err != nil {
		diags.AddAttributeError(path.Root(aliases[0].name), "Conflicting native attribute aliases",
			err.Error()+" Use either "+canonical+" or "+aliasPaths(aliases...)+".")
		return planned
	}
	if isSetString(chosen) {
		return chosen
	}
	return planned
}

func canonicalValue(plan, config *byokLeaseModel, name string) (types.String, types.String) {
	switch name {
	case "hostname":
		return config.Hostname, plan.Hostname
	case "plan_id":
		return config.PlanID, plan.PlanID
	case "image_id":
		return config.ImageID, plan.ImageID
	case "region":
		return config.Region, plan.Region
	}
	return types.StringNull(), types.StringNull()
}

func leaseListAlias(plan, config *byokLeaseModel, alias types.List) error {
	if alias.IsNull() || alias.IsUnknown() || len(alias.Elements()) == 0 {
		return nil
	}
	if !config.SSHPublicKeys.IsNull() {
		return fmt.Errorf("ssh_keys and ssh_public_keys are both set. Use one of them.")
	}
	plan.SSHPublicKeys = alias
	return nil
}

func leaseTTLAlias(plan, config *byokLeaseModel, creating bool) error {
	if isSetString(config.TTL) {
		seconds, err := parseLeaseTTL(config.TTL.ValueString())
		if err != nil {
			return err
		}
		if !config.TTLSeconds.IsNull() && !config.TTLSeconds.IsUnknown() && config.TTLSeconds.ValueInt64() != seconds {
			return fmt.Errorf("ttl = %q is %d seconds, but ttl_seconds = %d. Set one value, or make them equal.",
				config.TTL.ValueString(), seconds, config.TTLSeconds.ValueInt64())
		}
		plan.TTLSeconds = types.Int64Value(seconds)
		return nil
	}
	if !config.TTLSeconds.IsNull() && !config.TTLSeconds.IsUnknown() {
		plan.TTLSeconds = config.TTLSeconds
		return nil
	}
	if creating && (plan.TTLSeconds.IsNull() || plan.TTLSeconds.IsUnknown()) {
		return fmt.Errorf("set ttl (for example \"3h\") or ttl_seconds; the lease API requires a lifetime")
	}
	return nil
}

// leaseUnconfigured reports whether no spelling of a placement value is set.
// Optional+Computed attributes hold an unknown value in the plan when nothing is
// configured, so the plan cannot answer this; the configuration can.
func leaseUnconfigured(spellings ...types.String) bool {
	for _, value := range spellings {
		if !value.IsNull() {
			return false
		}
	}
	return true
}

// leaseAccessRecorded reports whether Terraform already records the lease's
// initial access. Creation requires exactly one of the SSH keys or a password, so
// a lease with none recorded can only have been imported: the read API never
// returns the installed access, and replacing a live, billable server only
// because Terraform cannot see its own creation inputs is the bug this avoids.
// byokLeaseResource.Update records the configured values instead. A recorded
// access value that changes still replaces, under either spelling.
func leaseAccessRecorded(ctx context.Context, state tfsdk.State) bool {
	if state.Raw.IsNull() {
		return false
	}
	var prior byokLeaseModel
	if diags := state.Get(ctx, &prior); diags.HasError() {
		// Cannot tell what was recorded, so keep the conservative rule.
		return true
	}
	return !prior.SSHPublicKeys.IsNull() || !prior.SSHKeys.IsNull() || !prior.Password.IsNull()
}

// leaseAccessReplace is the plan modifier for ssh_public_keys and its ssh_keys
// alias. Adoption is limited to a lease with no recorded access: once Terraform
// records the keys, changing either spelling replaces the lease, because the API
// installs them only at creation.
func leaseAccessReplace() planmodifier.List {
	return listplanmodifier.RequiresReplaceIf(func(ctx context.Context, req planmodifier.ListRequest, resp *listplanmodifier.RequiresReplaceIfFuncResponse) {
		resp.RequiresReplace = leaseAccessRecorded(ctx, req.State)
	},
		"Replaces the lease when the state already records initial access",
		"Replaces the lease when the state already records SSH keys or a password, because the lease API accepts them only at creation. An imported lease with no recorded access adopts the configured values instead.")
}

// leasePasswordReplace is the password counterpart of leaseAccessReplace.
func leasePasswordReplace() planmodifier.String {
	return stringplanmodifier.RequiresReplaceIf(func(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
		resp.RequiresReplace = leaseAccessRecorded(ctx, req.State)
	},
		"Replaces the lease when the state already records initial access",
		"Replaces the lease when the state already records SSH keys or a password, because the lease API accepts them only at creation. An imported lease with no recorded access adopts the configured values instead.")
}

// maxUSDPlanModifier gives the create-only reservation ceiling the ordinary
// ForceNew semantics every other create-only attribute has. The lease API
// accepts max_usd only at creation and the read API never returns it, so
// Terraform cannot keep a changed amount in place: a different amount replaces
// the lease.
//
// It also has to be honest about a value Terraform cannot know before apply. An
// unknown amount is planned as a replacement, exactly as
// stringplanmodifier.RequiresReplace treats an unknown value. That is what keeps
// both passes consistent: planning says "forces replacement", so the apply
// destroys and creates, and the create half never re-plans an existing lease with
// a value Terraform only just learned. Without it, the plan would report an
// in-place update that the apply can never perform, because the ceiling is fixed
// at create — a plan that misreports the action.
//
// A decimal-equal spelling is the same ceiling, so it never replaces the lease.
// It stays an in-place update that records the configured spelling, which is
// documented behaviour: the API returns the canonical decimal ("1" for a
// configured "1.00"), and Update adopts the configured amount so the next plan
// compares equal.
type maxUSDPlanModifier struct{}

func (maxUSDPlanModifier) Description(context.Context) string {
	return "Replaces the lease when the configured ceiling differs from the recorded one, including an amount that is only known during apply, and treats a decimal-equal spelling as the same ceiling"
}

func (m maxUSDPlanModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (maxUSDPlanModifier) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	// A create has no recorded amount to disagree with, and a destroy reads no
	// plan.
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	// An omitted ceiling is the computed value: Terraform proposes the recorded
	// amount (UseStateForUnknown puts an unknown one back), so there is nothing
	// to replace and nothing to change.
	if req.ConfigValue.IsNull() {
		return
	}
	// An amount Terraform cannot know yet is planned as a replacement, the same
	// way stringplanmodifier.RequiresReplace treats an unknown value. The apply
	// then destroys and creates, and the create records the amount once the
	// dependency has produced it.
	if req.ConfigValue.IsUnknown() || req.PlanValue.IsUnknown() {
		resp.RequiresReplace = true
		return
	}
	if !sameUSD(req.ConfigValue, req.StateValue) {
		resp.RequiresReplace = true
		return
	}
	// The same amount spelled differently is the same ceiling: not a
	// replacement. The plan carries the configured spelling, and Update records
	// it in place, so the next plan compares equal and is empty.
}

// sameUSD reports whether two decimal strings name the same USD amount. An
// unknown or unset value only matches the same unset or unknown value.
func sameUSD(planned, recorded types.String) bool {
	if planned.IsNull() || recorded.IsNull() || planned.IsUnknown() || recorded.IsUnknown() {
		return planned.IsNull() && recorded.IsNull()
	}
	return normalizeUSD(planned.ValueString()) == normalizeUSD(recorded.ValueString())
}

// normalizeUSD strips leading whole-digit zeros and trailing fractional zeros
// from a validated decimal string, so "1", "1.0" and "1.00" compare equal.
func normalizeUSD(amount string) string {
	whole, fraction, _ := strings.Cut(amount, ".")
	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}
	if fraction = strings.TrimRight(fraction, "0"); fraction == "" {
		return whole
	}
	return whole + "." + fraction
}

func (r *byokLeaseResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config byokLeaseModel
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
	credentialID := plan.CredentialID.ValueString()
	if plan.CredentialID.IsUnknown() || credentialID == "" {
		resolved, err := applyCredentialID(ctx, r.client, leaseSelectors(&plan))
		if err != nil {
			resp.Diagnostics.AddError("Could not resolve the BYOC connection", err.Error())
			return
		}
		credentialID = resolved
		plan.CredentialID = types.StringValue(resolved)
	}
	if plan.Hostname.IsUnknown() || plan.Hostname.ValueString() == "" {
		plan.Hostname = types.StringValue(generatedHostname())
	}
	// The ceiling is create-only, so a replacement must send what the
	// configuration asks for now, not the ceiling recorded for the lease being
	// replaced: a configuration that omits max_usd never asked for a ceiling,
	// and echoing the old amount would bill one it never named.
	maxUSD := config.MaxUSD.ValueString()
	if !config.MaxUSD.IsNull() && !config.MaxUSD.IsUnknown() {
		// Record the configured spelling. The plan cannot carry it when the
		// amount comes from another resource (it is unknown until apply), and an
		// omitted one is filled from the API below, so without this the state
		// would keep the API's canonical decimal and the configured amount would
		// never be recorded as written.
		plan.MaxUSD = config.MaxUSD
	}
	spec := client.ByokLeaseSpec{
		CredentialID: credentialID, Region: plan.Region.ValueString(),
		PlanID: plan.PlanID.ValueString(), ImageID: plan.ImageID.ValueString(),
		TTLSeconds: plan.TTLSeconds.ValueInt64(), MaxUSD: maxUSD, Hostname: plan.Hostname.ValueString(),
		UserData:   plan.UserData.ValueString(),
		ByokAccess: plan.access(ctx, &resp.Diagnostics),
	}
	if !plan.Labels.IsNull() && !plan.Labels.IsUnknown() {
		resp.Diagnostics.Append(plan.Labels.ElementsAs(ctx, &spec.Labels, false)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	lease, err := r.createGeneration(ctx, plan.CreationToken.ValueString(), spec)
	if lease.ID != "" {
		// The POST was accepted, so a billable lease exists. Record it before
		// reporting any create error: without state the next apply would name a
		// new creation_token and mint a second lease while this one is unowned.
		plan.refresh(lease)
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if err != nil {
		detail := err.Error()
		if client.OutcomeUnknown(err) {
			detail = leaseUnknownOutcomeDetail(err)
		} else if idempotencyPayloadMismatch(err) {
			detail = creationConflictDetail(ctx, err, isSetString(config.CreationToken), resp.Private, &resp.Diagnostics)
		}
		if lease.ID != "" && !createUnusableLeaseState(lease.State) {
			// Accepted but the follow-up read failed before the state was known.
			// An error would taint the lease and replace it on the next apply, so
			// warn and let the next plan refresh it.
			resp.Diagnostics.AddAttributeWarning(path.Root("state"), "BYOC lease "+lease.ID+" accepted but its state is not confirmed",
				fmt.Sprintf("The API accepted lease %s, so it is recorded in Terraform state. Run terraform plan again to refresh it. %v", lease.ID, err))
			return
		}
		resp.Diagnostics.AddError("Could not create BYOC lease", detail)
		return
	}
	result, waitErr := r.client.WaitByokLeaseRunning(ctx, lease.ID)
	if result.ID != "" {
		lease = result
	}
	plan.refresh(lease)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	warnByokLeaseState(&resp.Diagnostics, lease)
	switch lease.State {
	case "deleted", "failed", "needs_attention":
		// The accepted lease stays in state so a later plan reconciles it.
		resp.Diagnostics.AddError("BYOC lease "+lease.ID+" did not become running",
			terminalLeaseDetail(lease))
		return
	}
	if waitErr != nil {
		// The lease exists and is not terminal. Reporting an error would taint
		// the resource and make the next apply replace a live lease (a second
		// billing resource); a warning keeps the accepted lease in state and the
		// next plan simply refreshes it.
		resp.Diagnostics.AddAttributeWarning(path.Root("state"), "BYOC lease "+lease.ID+" accepted but readiness is not confirmed",
			fmt.Sprintf("The API accepted lease %s in state %q, so it is recorded in Terraform state. Run terraform plan again to refresh it. %v", lease.ID, lease.State, waitErr))
	}
}

// leaseUnknownOutcomeDetail explains a create whose every replay lost the
// response. Terraform discards provider private state when an apply fails, so the
// next apply generates a new creation_token and a new idempotency key: the API
// may already hold a lease under the failed key, and a blind retry would create a
// second billable lease. The key names the request to reconcile first, and an
// explicit creation_token is what makes a retry replay the same request.
func leaseUnknownOutcomeDetail(err error) string {
	key := client.UnknownOutcomeKey(err)
	if key == "" {
		return err.Error()
	}
	return fmt.Sprintf("%v\n\nThe API did not confirm whether the lease was created. A lease may already exist under idempotency key %s. Check the PoolFuse dashboard or CLI (or list leases) for it before applying again: a re-apply after a failed apply starts a new creation_token and idempotency key, so it would create a second lease. Setting an explicit creation_token in the configuration makes re-applies idempotent across failed applies.", err, key)
}

const maxByokLeaseGenerations = 64

// createGeneration walks deterministic idempotency generations until it finds the first lease
// that is not a confirmed terminal from an earlier apply. The API replays one lease per key for
// ever, so a new key is the only way to recreate an expired or destroyed lease.
func (r *byokLeaseResource) createGeneration(ctx context.Context, token string, spec client.ByokLeaseSpec) (client.ByokLease, error) {
	started, err := r.client.ServerTime(ctx)
	if err != nil {
		return client.ByokLease{}, fmt.Errorf("read the API clock: %w", err)
	}
	identity, err := json.Marshal(spec)
	if err != nil {
		return client.ByokLease{}, fmt.Errorf("encode lease creation: %w", err)
	}
	// Leases this walk did not create before it started. A lease in this set must never be
	// walked past, even if its createdAt looks old because the Date header is whole seconds.
	createdByWalk := map[string]struct{}{}
	for generation := 0; generation < maxByokLeaseGenerations; generation++ {
		key := r.client.WriteKey("create-byok-lease", token, string(identity), strconv.Itoa(generation))
		posted, err := r.client.CreateByokLease(ctx, spec, key)
		if err != nil {
			return client.ByokLease{}, err
		}
		// The POST body can itself be a cached replay, so read the lease again.
		lease, err := r.client.GetByokLease(ctx, posted.ID)
		if err != nil {
			// The POST was accepted: return what the accept body proved so the
			// caller can record the lease before reporting the read failure.
			return posted, err
		}
		predates, err := leasePredates(lease, started)
		if err != nil {
			return client.ByokLease{}, err
		}
		if !predates {
			createdByWalk[lease.ID] = struct{}{}
		}
		switch lease.State {
		case "needs_attention":
			return lease, fmt.Errorf(
				"lease %s is halted with needs_attention; it will not clear by retrying. Check the server in your provider account and contact PoolFuse support", lease.ID)
		case "deleted":
			if !lease.ConfirmedDeleted() {
				return lease, fmt.Errorf(
					"lease %s is deleted but the provider has not confirmed absence; the relay still owns cleanup", lease.ID)
			}
			if _, mine := createdByWalk[lease.ID]; mine {
				return lease, fmt.Errorf("lease %s was deleted before it reached running; refusing to create another", lease.ID)
			}
			if predates {
				continue
			}
			return lease, fmt.Errorf("lease %s was deleted before it reached running; refusing to create another", lease.ID)
		case "failed":
			if _, mine := createdByWalk[lease.ID]; mine {
				return lease, fmt.Errorf("lease %s failed during this apply", lease.ID)
			}
			if predates {
				continue
			}
			return lease, fmt.Errorf("lease %s failed during this apply", lease.ID)
		case "deleting", "overdue":
			return lease, fmt.Errorf(
				"lease %s is %s; the relay is still cleaning up. Retry after provider-confirmed absence", lease.ID, lease.State)
		default:
			return lease, nil
		}
	}
	return client.ByokLease{}, fmt.Errorf(
		"no unused lease generation after %d attempts; set creation_token to a fresh value and apply again", maxByokLeaseGenerations)
}

// createUnusableLeaseState lists the states where an accepted lease cannot be
// reported as a usable create: the operator must act, and the resource is kept
// in state for the next plan to reconcile.
func createUnusableLeaseState(state string) bool {
	switch state {
	case "deleted", "failed", "needs_attention", "deleting", "overdue":
		return true
	}
	return false
}

// leasePredates reports whether the lease was created before this apply started, using the API's
// Date header and the lease's own createdAt timestamp rather than the local clock. Date has whole
// second precision while createdAt has milliseconds, so a lease posted by this same walk can fall
// just before the parsed Date; treat that one-second window as current and let createdByWalk keep
// the walk from passing one of its own leases.
func leasePredates(lease client.ByokLease, started time.Time) (bool, error) {
	created, err := time.Parse(time.RFC3339Nano, lease.CreatedAt)
	if err != nil {
		return false, fmt.Errorf("lease %s has an invalid createdAt timestamp", lease.ID)
	}
	return created.Before(started.Add(-time.Second)), nil
}

func terminalLeaseDetail(lease client.ByokLease) string {
	switch lease.State {
	case "needs_attention":
		return fmt.Sprintf("lease %s is halted with needs_attention; it will not clear by retrying. Check the server in your provider account and contact PoolFuse support", lease.ID)
	case "deleted":
		return fmt.Sprintf("lease %s was deleted before it reached running", lease.ID)
	default:
		return fmt.Sprintf("lease %s reached state %s", lease.ID, lease.State)
	}
}

func (r *byokLeaseResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state byokLeaseModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.CreationToken = keepCreationToken(ctx, state.CreationToken, req.Private, &resp.Diagnostics)
	lease, err := r.client.GetByokLease(ctx, state.ID.ValueString())
	switch {
	case client.IsNotFound(err):
		// A lease row is never hard-deleted, and own-scope keys only see their
		// own lineage (src/modules/byok/lease-routes.ts), so a 404 for a lease
		// last seen live is usually a rotated key, not an absent lease.
		if state.State.IsNull() {
			// Import copies only the id, so a 404 here means this key cannot see
			// the lease: it does not exist, or a different key created it. Fail
			// loudly instead of importing an empty resource over a live lease.
			resp.Diagnostics.AddError("Could not import BYOC lease "+state.ID.ValueString(),
				"The API returns 404 for this lease ID. Either no lease has that ID, or it belongs to a different API key: an own-scope key only sees the leases it created, so a lease that is invisible to the configured key cannot be imported. Check the ID, then import with the key that created the lease (or read the id from the dashboard).")
			return
		}
		if leaseMayStillRun(state.State.ValueString()) || unconfirmedDeletion(state) {
			resp.Diagnostics.AddError("BYOC lease "+state.ID.ValueString()+" is no longer visible",
				"The API returns 404 for a lease that was "+state.State.ValueString()+" in state. This is usually an API key with a different lineage: an own-scope key only sees leases it created, and the lease keeps running to its TTL. Keep the state and check api_key_id (or the dashboard) before removing it. If the old key cannot be restored, this resource blocks every plan in this state: run terraform state rm "+"poolfuse_byok_lease.<address>"+" and accept that the lease runs to its TTL and must be cleaned up in the dashboard.")
			return
		}
		resp.State.RemoveResource(ctx)
	case err != nil:
		resp.Diagnostics.AddError("Could not read BYOC lease", err.Error())
	case lease.ConfirmedDeleted():
		resp.State.RemoveResource(ctx)
	case lease.State == "failed" && strings.TrimSpace(lease.ServerID) == "":
		// The API records no provider server for this failed lease, so nothing
		// exists to bill. `failed` alone is not proof: see below.
		resp.State.RemoveResource(ctx)
	default:
		state.refresh(lease)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		warnByokLeaseState(&resp.Diagnostics, lease)
	}
}

// unconfirmedDeletion reports a lease marked deleted whose provider absence was
// never confirmed: the relay still owns cleanup, so a 404 is not proof.
func unconfirmedDeletion(state byokLeaseModel) bool {
	return state.State.ValueString() == "deleted" && !state.AbsenceConfirmed.ValueBool()
}

// leaseMayStillRun reports whether a recorded lease state can still own a
// billable server. A 404 for one of these is not evidence of absence.
func leaseMayStillRun(state string) bool {
	switch state {
	case "running", "provisioning", "deleting", "overdue", "failed", "needs_attention":
		return true
	}
	return false
}

// warnByokLeaseState tells the operator what to do about a lease that is not
// plainly healthy. Every warned state stays in state, so a silent refresh would
// leave a failed teardown or a billable server invisible.
func warnByokLeaseState(diags *diag.Diagnostics, lease client.ByokLease) {
	switch lease.State {
	case "overdue":
		diags.AddAttributeWarning(path.Root("state"), "BYOC lease is overdue",
			fmt.Sprintf("The relay has not reaped lease %s within its deadline. Check the server in the provider account and contact PoolFuse support; the reservation stays open until the lease is resolved.", lease.ID))
	case "needs_attention":
		diags.AddAttributeWarning(path.Root("state"), "BYOC lease needs attention",
			fmt.Sprintf("Lease %s is halted and will not clear by retrying. Check the server in the provider account and contact PoolFuse support before destroying or re-creating it.", lease.ID))
	case "failed":
		if serverID := strings.TrimSpace(lease.ServerID); serverID != "" {
			// `failed` does not require confirmed absence: the projection keeps
			// the last known server id (src/modules/resources/workflows/
			// relay-lease-action.ts). This lease may still bill.
			diags.AddAttributeWarning(path.Root("state"), "BYOC lease failed with a provider server recorded",
				fmt.Sprintf("Lease %s is failed but the API still records provider server %s, so absence is not proven. Check that server in your provider console, and contact PoolFuse support to resolve the lease; nothing here will delete it automatically.", lease.ID, serverID))
		}
	case "deleted":
		if !lease.ConfirmedDeleted() {
			diags.AddAttributeWarning(path.Root("state"), "BYOC lease deletion is not confirmed",
				fmt.Sprintf("Lease %s is deleted but the provider has not confirmed absence. The relay still owns cleanup; keep the state until absence is confirmed.", lease.ID))
		}
	}
}

func (r *byokLeaseResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, prior, config byokLeaseModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if req.Config.Schema != nil {
		resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	// An update can only ever record creation inputs the read API cannot return:
	// everything else replaces the lease, because the API accepts configuration
	// only at creation. So a difference here means an imported lease adopting the
	// configured values (leaseAccessRecorded); nothing is sent to the API. Once
	// the state records access, a different value is a change the API cannot
	// apply, so it stays a difference and fails adoptionOnly below.
	adopted := prior
	if !leaseAccessRecorded(ctx, req.State) {
		adopted.SSHPublicKeys, adopted.SSHKeys, adopted.Password = plan.SSHPublicKeys, plan.SSHKeys, plan.Password
	}
	// The ceiling is create-only, so maxUSDPlanModifier plans a replacement for a
	// different amount and for an amount Terraform only learns during apply: the
	// plan says "forces replacement", so this function should never see a
	// different ceiling. Keep the refusal as defence in depth, because recording
	// an amount the lease does not have would be a silent lie, and a destroy of a
	// running, billable lease must never be an accident here.
	plannedMaxUSD := plan.MaxUSD
	if plannedMaxUSD.IsUnknown() {
		switch {
		case config.MaxUSD.IsUnknown():
			// Leave it unknown; the check below reports it.
		case config.MaxUSD.IsNull():
			// The configuration names no ceiling, so this is a computed value the
			// read API resolves, not a request to change it.
			plannedMaxUSD = prior.MaxUSD
		default:
			plannedMaxUSD = config.MaxUSD
		}
	}
	if plannedMaxUSD.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("max_usd"), "max_usd is not known yet",
			"The ceiling is create-only, so it cannot be recorded while its value is unknown. Nothing was changed: apply again once max_usd is known.")
		return
	}
	if !sameUSD(plannedMaxUSD, prior.MaxUSD) {
		resp.Diagnostics.AddAttributeError(path.Root("max_usd"), "max_usd is fixed at create",
			fmt.Sprintf("max_usd changed to %s but this lease was created with %s; max_usd is fixed at create. Nothing was changed. Run `terraform apply -replace=<address>` to recreate the lease with the new ceiling, or restore %s.",
				plannedMaxUSD.ValueString(), prior.MaxUSD.ValueString(), prior.MaxUSD.ValueString()))
		return
	}
	// A different spelling of the same amount, not a different ceiling.
	adopted.MaxUSD = plannedMaxUSD
	if adopted.SSHPublicKeys.IsUnknown() || adopted.SSHKeys.IsUnknown() || adopted.Password.IsUnknown() {
		resp.Diagnostics.AddError("BYOC lease update requires replacement",
			"The planned initial access is not known yet, so it cannot be recorded. Apply again once the SSH keys or password are known.")
		return
	}
	next := req.State
	resp.Diagnostics.Append(next.Set(ctx, &adopted)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !adoptionOnly(req.Plan.Raw, next.Raw) {
		resp.Diagnostics.AddError("BYOC lease update requires replacement", "The lease API accepts configuration only at creation.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &adopted)...)
}

// adoptionOnly reports whether the plan differs from the adopted state only in
// values the plan leaves unknown. A computed value the plan does not resolve
// keeps its recorded value, so it is not a change the API would have to apply;
// any other difference is.
func adoptionOnly(planned, adopted tftypes.Value) bool {
	var plannedFields, adoptedFields map[string]tftypes.Value
	if err := planned.As(&plannedFields); err != nil {
		return false
	}
	if err := adopted.As(&adoptedFields); err != nil {
		return false
	}
	for name, value := range plannedFields {
		if !value.IsKnown() {
			continue
		}
		recorded, ok := adoptedFields[name]
		if !ok || !value.Equal(recorded) {
			return false
		}
	}
	return true
}

// ImportState adopts an existing lease by id, matching docs/resources/byok_lease.md.
// The read API returns the resolved connection, plan, image, region, the
// lifetime (createdAt..expiresAt), the labels and the reservation ceiling
// (reserve.maxUsd), so a configuration that names those values plans without a
// replacement. Values the read API cannot return are split in two: the initial
// access (SSH keys or password) is adopted from the configuration, because
// creation requires it and Terraform can only be seeing an imported lease; the
// hostname (or its name alias) and user_data still replace, because there is no
// way to prove the configuration matches what was installed.
func (r *byokLeaseResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

var (
	_ resource.ResourceWithModifyPlan  = (*byokLeaseResource)(nil)
	_ resource.ResourceWithImportState = (*byokLeaseResource)(nil)
)

func (r *byokLeaseResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state byokLeaseModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	id := state.ID.ValueString()
	lease, err := r.client.DeleteByokLease(ctx, id, r.client.WriteKey("byok-lease-delete", id))
	if client.IsNotFound(err) {
		// Same caveat as Read: a lease that was live does not become absent
		// because an own-scope key can no longer see it.
		if leaseMayStillRun(state.State.ValueString()) || unconfirmedDeletion(state) {
			resp.Diagnostics.AddError("BYOC lease "+id+" is no longer visible",
				"The API returns 404 for a lease that was "+state.State.ValueString()+" in state. This is usually an API key with a different lineage; the server may still be running. Keep the state and check api_key_id (or the dashboard) before removing it. If the old key cannot be restored, run terraform state rm "+"poolfuse_byok_lease.<address>"+" and accept that the lease runs to its TTL and must be cleaned up in the dashboard.")
			return
		}
		return
	}
	if err == nil && lease.State == "failed" {
		if strings.TrimSpace(lease.ServerID) == "" {
			// No provider server is recorded, so nothing exists to bill.
			return
		}
		// `failed` alone is not proof of absence: the API keeps the last known
		// server id and never retries the provider delete for a failed lease.
		err = fmt.Errorf("lease %s failed but the API still records provider server %s, so absence is not proven. Check that server in your provider console, then contact PoolFuse support to resolve the lease", id, strings.TrimSpace(lease.ServerID))
	}
	if err == nil && lease.State == "needs_attention" {
		err = fmt.Errorf("lease %s is halted with needs_attention; it will not clear by retrying. Check the server in your provider account and contact PoolFuse support", id)
	}
	if err == nil && !lease.ConfirmedDeleted() {
		err = r.client.WaitByokLeaseDeleted(ctx, id)
	}
	if err != nil {
		// Name the lease: an unconfirmed deletion may leave a billable server.
		resp.Diagnostics.AddError("Could not confirm BYOC lease "+id+" deletion", err.Error())
	}
}

func (m *byokLeaseModel) refresh(lease client.ByokLease) {
	priorLabels := m.Labels
	m.ID = types.StringValue(lease.ID)
	m.ProviderKey = nullableString(lease.Provider)
	m.State = nullableString(lease.State)
	m.ServerID = nullableString(lease.ServerID)
	m.IPv4 = nullableString(lease.IPv4)
	m.IPv6 = nullableString(lease.IPv6)
	m.ExpiresAt = nullableString(lease.ExpiresAt)
	m.PlanSlug = types.StringPointerValue(lease.PlanSlug)
	m.ImageSlug = types.StringPointerValue(lease.ImageSlug)
	m.AbsenceConfirmed = types.BoolPointerValue(lease.AbsenceConfirmed)
	m.HourlyUSD = nullableString(lease.Reserve.HourlyUSD)
	m.ReservedUSD = nullableString(lease.Reserve.ReservedUSD)
	m.ConsumedUSD = types.StringPointerValue(lease.Reserve.ConsumedUSD)
	if (m.TTLSeconds.IsNull() || m.TTLSeconds.IsUnknown()) && lease.CreatedAt != "" && lease.ExpiresAt != "" {
		// An imported lease has no ttl_seconds in the read API; the lifetime is
		// the distance between the two timestamps the API does return.
		if created, err := time.Parse(time.RFC3339Nano, lease.CreatedAt); err == nil {
			if expires, err := time.Parse(time.RFC3339Nano, lease.ExpiresAt); err == nil {
				if seconds := int64(expires.Sub(created) / time.Second); seconds > 0 {
					m.TTLSeconds = types.Int64Value(seconds)
				}
			}
		}
	}
	m.Labels = labelsForState(priorLabels, lease.Labels)
	// Populate placement values for import and for a slug request: the API
	// returns the native plan/image id it resolved.
	for field, value := range map[*types.String]string{
		&m.CredentialID: lease.CredentialID,
		&m.PlanID:       lease.PlanID, &m.ImageID: lease.ImageID, &m.Region: lease.Region,
	} {
		if field.IsNull() || field.IsUnknown() {
			*field = nullableString(value)
		}
	}
	if (m.MaxUSD.IsNull() || m.MaxUSD.IsUnknown()) && strings.TrimSpace(lease.Reserve.MaxUSD) != "" {
		// The reservation ceiling is returned as the canonical decimal the API
		// accepted ("1" for a configured "1.00"), so an imported lease, and a
		// create that omitted the value, adopt it instead of planning a
		// replacement; Update compares the two spellings as the same amount. A
		// recorded value is never overwritten:
		// the ceiling is create-only, and rewriting the configured spelling would
		// make every read a change.
		m.MaxUSD = types.StringValue(strings.TrimSpace(lease.Reserve.MaxUSD))
	}
}
