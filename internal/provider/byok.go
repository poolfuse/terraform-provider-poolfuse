package provider

import (
	"context"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

var byokHostname = stringvalidator.RegexMatches(
	regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`),
	"Use 3–63 lowercase ASCII letters, digits, or hyphens, with an alphanumeric first and last character.",
)

var byokPasswordPattern = regexp.MustCompile(`^[A-Za-z0-9!@#$%^&*]{24}$`)

var byokUUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// A creation token only seeds the idempotency key; it is never sent to the API as-is.
// Keep it stable and unique per resource instance, including for_each and modules.
var byokCreationTokenPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$`)

var byokCreationToken = stringvalidator.RegexMatches(byokCreationTokenPattern,
	"Use 8 to 128 letters, digits, or . _ : - and start with a letter or digit.")

type byokPasswordValidator struct{}

func (byokPasswordValidator) Description(context.Context) string {
	return "Use 24 characters from A–Z, a–z, 0–9, and !@#$%^&*."
}

func (v byokPasswordValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v byokPasswordValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !req.ConfigValue.IsNull() && !req.ConfigValue.IsUnknown() && !byokPasswordPattern.MatchString(req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid BYOC password format", v.Description(ctx))
	}
}

// microUSDPrecision is the number of fractional digits the lease API keeps. The
// API stores the reservation ceiling as integer micro-dollars, so it truncates a
// finer amount. A configured value is still recorded as written, so the plan
// after a create stays empty; an imported lease records the truncated value, and
// a configuration finer than this then plans a replacement that changes nothing
// billable.
const microUSDPrecision = 6

var byokUSDDecimalPattern = regexp.MustCompile(`^[0-9]{1,10}(\.[0-9]{1,18})?$`)

// byokUSDPrecision rejects a decimal string with more than microUSDPrecision
// fractional digits. It runs alongside the grammar validator and only adds a
// rejection: every value the API stores exactly is still accepted.
type byokUSDPrecision struct{}

func (byokUSDPrecision) Description(context.Context) string {
	return "Use at most 6 decimal places: the API stores the amount as micro-dollars and drops any finer digits."
}

func (v byokUSDPrecision) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v byokUSDPrecision) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	if !byokUSDDecimalPattern.MatchString(value) {
		// The grammar validator reports a malformed amount; a second diagnostic
		// would only repeat it.
		return
	}
	_, fraction, _ := strings.Cut(value, ".")
	if len(strings.TrimRight(fraction, "0")) > microUSDPrecision {
		resp.Diagnostics.AddAttributeError(req.Path, "Too many decimal places in max_usd", v.Description(ctx))
	}
}

type byokAccessModel struct {
	SSHPublicKeys types.List   `tfsdk:"ssh_public_keys"`
	Password      types.String `tfsdk:"password"`
}

// addByokAccess adds the initial-access attributes. exactlyOne requires one of
// them in the schema, aliasable marks ssh_public_keys computed so ssh_keys can be
// the only configured spelling, and adoptUntracked selects the lease's create-only
// rules: access the read API cannot return is kept when the configuration stops
// naming it, and adopted on an import, instead of replacing a live lease (see
// leaseAccessReplace and leasePasswordReplace).
func addByokAccess(attributes map[string]schema.Attribute, exactlyOne, aliasable, adoptUntracked bool) {
	accessValidator := listvalidator.ConflictsWith(path.MatchRoot("password"))
	if exactlyOne && !aliasable {
		accessValidator = listvalidator.ExactlyOneOf(path.MatchRoot("password"))
	}
	replace := listplanmodifier.RequiresReplace()
	if adoptUntracked {
		replace = leaseAccessReplace()
	}
	modifiers := []planmodifier.List{replace}
	if aliasable {
		// ssh_keys is a native alias for this attribute, so the caller may leave
		// the canonical spelling out of the configuration entirely.
		modifiers = []planmodifier.List{listplanmodifier.UseStateForUnknown(), replace}
	}
	attributes["ssh_public_keys"] = schema.ListAttribute{
		Optional: true, Computed: aliasable, ElementType: types.StringType, Description: "SSH public keys to install on creation. ssh_keys is a native alias.",
		PlanModifiers: modifiers,
		Validators: []validator.List{
			accessValidator,
			listvalidator.SizeBetween(1, 10),
			listvalidator.ValueStringsAre(stringvalidator.LengthBetween(16, 8192)),
		},
	}
	password := byokInput("Initial server password. Supply SSH public keys or a password.", false, byokPasswordValidator{})
	password.Sensitive = true
	if adoptUntracked {
		// The read API never returns the password either, and the lease installs
		// it only at creation, so a configuration that stops naming it keeps the
		// recorded value instead of replacing a running, billable lease. A
		// genuinely different password still replaces (leasePasswordReplace),
		// and Sensitive keeps the value out of plan and apply output.
		password.Computed = true
		password.Description += " Removing it from an existing lease's configuration keeps the recorded value, because the API installs it only at creation."
		password.PlanModifiers = []planmodifier.String{stringplanmodifier.UseStateForUnknown(), leasePasswordReplace()}
	}
	attributes["password"] = password
}

func (m byokAccessModel) access(ctx context.Context, diags *diag.Diagnostics) client.ByokAccess {
	var result client.ByokAccess
	// An unknown value is never sent: a Computed password the configuration does
	// not name arrives unknown, and it is not initial access. Terraform re-plans
	// a create whose access is still unknown before it calls the provider.
	keys := !m.SSHPublicKeys.IsNull() && !m.SSHPublicKeys.IsUnknown()
	hasPassword := !m.Password.IsNull() && !m.Password.IsUnknown()
	if keys == hasPassword {
		diags.AddError("Initial server access required", "Configure exactly one of ssh_public_keys or password when creating a BYOC server or lease.")
		return result
	}
	if keys {
		diags.Append(m.SSHPublicKeys.ElementsAs(ctx, &result.SSHPublicKeys, false)...)
	} else {
		result.Password = m.Password.ValueString()
	}
	return result
}

func byokInput(description string, required bool, validators ...validator.String) schema.StringAttribute {
	return schema.StringAttribute{
		Required: required, Optional: !required, Description: description,
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		Validators:    validators,
	}
}

func byokOutput(description string) schema.StringAttribute {
	return schema.StringAttribute{Computed: true, Description: description}
}

func byokID() schema.StringAttribute {
	id := byokOutput("The PoolFuse resource ID.")
	id.PlanModifiers = []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	return id
}

// stringMapValue renders an API label map for state. A nil map means the API
// returned no labels at all, which maps to null.
func stringMapValue(values map[string]string) types.Map {
	if values == nil {
		return types.MapNull(types.StringType)
	}
	elements := make(map[string]attr.Value, len(values))
	for key, value := range values {
		elements[key] = types.StringValue(value)
	}
	return types.MapValueMust(types.StringType, elements)
}

// labelsForState keeps a configured empty map converged. The API returns
// `labels: null` when a server has no labels, so recording null for a config
// that says `labels = {}` would show the same diff on every plan.
func labelsForState(prior types.Map, server map[string]string) types.Map {
	if server != nil {
		return stringMapValue(server)
	}
	if !prior.IsNull() && !prior.IsUnknown() && len(prior.Elements()) == 0 {
		return types.MapValueMust(types.StringType, map[string]attr.Value{})
	}
	return types.MapNull(types.StringType)
}
