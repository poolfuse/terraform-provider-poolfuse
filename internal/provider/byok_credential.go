package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

type byokCredentialResource struct{ client *client.Client }

// creation-token claims are process-wide. terraform-plugin-framework builds a new
// resource object for every RPC (fwserver Resource returns resourceFunc()), so
// state on the resource cannot see a second block, and Terraform applies blocks
// in parallel. Keying by API origin and key id also joins aliased provider
// configurations that point at the same tenant; the token is hashed so it never
// appears in a message or a log.
var (
	tokenClaimsMu sync.Mutex
	tokenClaims   = map[string]struct{}{}
)

type tokenClaim struct {
	key      string
	released bool
}

func claimCreationToken(c *client.Client, token string) (*tokenClaim, bool) {
	origin, keyID := c.Identity()
	claim := &tokenClaim{key: origin + "\x00" + keyID + "\x00" + tokenHash(token)}
	tokenClaimsMu.Lock()
	defer tokenClaimsMu.Unlock()
	if _, exists := tokenClaims[claim.key]; exists {
		return nil, false
	}
	tokenClaims[claim.key] = struct{}{}
	return claim, true
}

// release frees the claim so a later Create in the same process may retry it.
func (c *tokenClaim) release() {
	if c == nil || c.released {
		return
	}
	c.released = true
	tokenClaimsMu.Lock()
	delete(tokenClaims, c.key)
	tokenClaimsMu.Unlock()
}

// resetTokenClaims clears the process registry. Tests use it to model a new
// provider process, which is what a retried apply after a killed run is.
func resetTokenClaims() {
	tokenClaimsMu.Lock()
	tokenClaims = map[string]struct{}{}
	tokenClaimsMu.Unlock()
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

type byokCredentialModel struct {
	ID             types.String `tfsdk:"id"`
	CreationToken  types.String `tfsdk:"creation_token"`
	ProviderKey    types.String `tfsdk:"provider_key"`
	Label          types.String `tfsdk:"label"`
	Kind           types.String `tfsdk:"kind"`
	RelayURL       types.String `tfsdk:"relay_url"`
	RelayKeyID     types.String `tfsdk:"relay_key_id"`
	HetznerMarker  types.String `tfsdk:"hetzner_marker"`
	ConfigJSON     types.String `tfsdk:"config_json"`
	CredentialJSON types.String `tfsdk:"credential_json"`
	Validate       types.Bool   `tfsdk:"validate"`
	Status         types.String `tfsdk:"status"`
	ValidatedAt    types.Int64  `tfsdk:"validated_at"`
	CreatedAt      types.Int64  `tfsdk:"created_at"`
}

func newByokCredential() resource.Resource { return &byokCredentialResource{} }

func (r *byokCredentialResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_byok_credential"
}

func (r *byokCredentialResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configuredClient(req.ProviderData, &resp.Diagnostics)
}

func (r *byokCredentialResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	configJSON := byokInput("Custodial provider configuration as a JSON object. Defaults to an empty object.", false)
	configJSON.Sensitive = true
	credentialJSON := byokInput("Custodial provider credentials as a JSON object.", false)
	credentialJSON.Sensitive = true
	resp.Schema = schema.Schema{
		Description: "Connect a customer provider account through a non-custodial relay or with custodial credentials.",
		Attributes: map[string]schema.Attribute{
			"id": byokID(),
			"creation_token": schema.StringAttribute{
				Optional: true,
				Description: "Optional stable token for this connection. With a token, a crash retry replays the same create. " +
					"Without one, each create uses a fresh key, so a retry after a committed create fails loudly with provider_account_already_connected. " +
					"Give a replacement (for example a secret rotation) a new token.",
				Validators:    []validator.String{byokCreationToken},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"provider_key": byokInput("Upstream cloud provider key.", true,
				stringvalidator.OneOf("digitalocean", "hetzner", "linode", "upcloud", "openstack", "lunanode", "mythic", "fotbo", "cherry", "dataforest", "virtua", "latitude", "cubepath", "xzone", "tiktalik", "ramnode", "rarecloud")),
			"label": byokInput("Label for the connection.", true, stringvalidator.LengthBetween(1, 64)),
			"kind": byokInput("Connection kind. Use customer_relay or custodial.", true,
				stringvalidator.OneOf("customer_relay", "custodial")),
			"relay_url": byokInput("HTTPS origin of the non-custodial relay, for example https://relay.example.com or a workers.dev URL.", false,
				stringvalidator.RegexMatches(regexp.MustCompile(`^https://[A-Za-z0-9][A-Za-z0-9.-]*/?$`),
					"Use an HTTPS relay origin such as https://relay.example.com.")),
			"relay_key_id": byokInput("Relay key ID as 64 lowercase hexadecimal characters.", false,
				stringvalidator.RegexMatches(regexp.MustCompile(`^[a-f0-9]{64}$`), "Use a lowercase hexadecimal relay key ID.")),
			"hetzner_marker": byokInput("Hetzner provider identity marker UUID. Required when creating a Hetzner customer_relay connection; forbidden for other providers.", false,
				stringvalidator.RegexMatches(byokUUIDPattern, "Use a valid UUID for hetzner_marker.")),
			"config_json":     configJSON,
			"credential_json": credentialJSON,
			"validate": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true),
				Description: "Validate custodial credentials on creation or when switched on. Defaults to true."},
			"status":       byokOutput("Connection validation status."),
			"validated_at": schema.Int64Attribute{Computed: true, Description: "Unix timestamp of the most recent validation, as returned by the API."},
			"created_at":   schema.Int64Attribute{Computed: true, Description: "Unix timestamp of connection creation, as returned by the API."},
		},
	}
}

var (
	_ resource.ResourceWithValidateConfig = (*byokCredentialResource)(nil)
	_ resource.ResourceWithImportState    = (*byokCredentialResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*byokCredentialResource)(nil)
)

func (r *byokCredentialResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config byokCredentialModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if !resp.Diagnostics.HasError() {
		config.spec(&resp.Diagnostics)
	}
}

func (m byokCredentialModel) spec(diags *diag.Diagnostics) client.ByokCredentialSpec {
	spec := client.ByokCredentialSpec{Kind: m.Kind.ValueString(), Label: m.Label.ValueString(), ProviderKey: m.ProviderKey.ValueString()}
	switch spec.Kind {
	case "customer_relay":
		disallowByokField(diags, "config_json", m.ConfigJSON, spec.Kind)
		disallowByokField(diags, "credential_json", m.CredentialJSON, spec.Kind)
		if !m.ProviderKey.IsNull() && !m.ProviderKey.IsUnknown() {
			if !slices.Contains([]string{"hetzner", "digitalocean"}, spec.ProviderKey) {
				diags.AddAttributeError(path.Root("provider_key"), "Unsupported relay provider", "Use hetzner or digitalocean for a customer_relay connection.")
			}
			if spec.ProviderKey != "hetzner" {
				disallowByokField(diags, "hetzner_marker", m.HetznerMarker, "a non-Hetzner relay")
			}
		}
		spec.Relay = &client.ByokRelay{URL: m.RelayURL.ValueString(), KeyID: m.RelayKeyID.ValueString()}
		spec.HetznerMarker = m.HetznerMarker.ValueString()
	case "custodial":
		disallowByokField(diags, "relay_url", m.RelayURL, spec.Kind)
		disallowByokField(diags, "relay_key_id", m.RelayKeyID, spec.Kind)
		disallowByokField(diags, "hetzner_marker", m.HetznerMarker, spec.Kind)
		spec.Config = byokJSONObject(diags, "config_json", m.ConfigJSON)
		spec.Credential = byokJSONObject(diags, "credential_json", m.CredentialJSON)
	}
	return spec
}

// requireCreateSecrets enforces the create-time fields. They are not required by
// ValidateConfig because the read API never returns relay_key_id, relay_url,
// config_json or credential_json: an imported connection is configured without
// them, and demanding them would make import impossible.
func (m byokCredentialModel) requireCreateSecrets(diags *diag.Diagnostics) {
	switch m.Kind.ValueString() {
	case "customer_relay":
		if m.RelayURL.IsNull() || m.RelayURL.IsUnknown() {
			diags.AddAttributeError(path.Root("relay_url"), "Relay setting required", "Configure relay_url when creating a customer_relay connection.")
		}
		if m.RelayKeyID.IsNull() || m.RelayKeyID.IsUnknown() {
			diags.AddAttributeError(path.Root("relay_key_id"), "Relay setting required", "Configure relay_key_id when creating a customer_relay connection.")
		}
		if m.ProviderKey.ValueString() == "hetzner" && (m.HetznerMarker.IsNull() || m.HetznerMarker.IsUnknown() || strings.TrimSpace(m.HetznerMarker.ValueString()) == "") {
			diags.AddAttributeError(path.Root("hetzner_marker"), "Hetzner identity marker required", "Configure hetzner_marker (UUID) when creating a Hetzner customer_relay connection.")
		}
	case "custodial":
		if m.CredentialJSON.IsNull() || m.CredentialJSON.IsUnknown() {
			diags.AddAttributeError(path.Root("credential_json"), "Custodial credentials required", "Configure credential_json when creating a custodial connection.")
		}
	}
}

func disallowByokField(diags *diag.Diagnostics, name string, value types.String, kind string) {
	if !value.IsNull() && !value.IsUnknown() {
		diags.AddAttributeError(path.Root(name), "Incompatible connection setting", "Omit this attribute for "+kind+".")
	}
}

func byokJSONObject(diags *diag.Diagnostics, name string, value types.String) json.RawMessage {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	raw := json.RawMessage(value.ValueString())
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		diags.AddAttributeError(path.Root(name), "Invalid JSON object", "Provide a valid JSON object.")
		return nil
	}
	return raw
}

func (r *byokCredentialResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan byokCredentialModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spec := plan.spec(&resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.requireCreateSecrets(&resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	token := strings.TrimSpace(plan.CreationToken.ValueString())
	var claim *tokenClaim
	if token != "" {
		claimed, ok := claimCreationToken(r.client, token)
		if !ok {
			resp.Diagnostics.AddAttributeError(path.Root("creation_token"), "creation_token is used more than once",
				"Another poolfuse_byok_credential in this provider configuration uses the same creation_token. Terraform applies resources in parallel, so a shared token would make two state entries adopt one connection. Give each block its own token, for example creation_token = \"${var.token}-${each.key}\".")
			return
		}
		claim = claimed
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	// With a token the connection id is deterministic, so a pre-list proves
	// whether the returned row already existed. Without a token the id is a fresh
	// UUID and cannot pre-exist.
	var prelisted map[string]bool
	listChecked := true
	if token != "" {
		prelisted, listChecked = r.liveCredentialIDs(ctx)
	}
	connection, err := r.client.CreateByokCredential(ctx, spec, r.createKey(plan, spec))
	if err != nil {
		// A definitive failure created nothing, so Terraform may retry this block
		// in the same process; an unknown outcome keeps the claim because the
		// connection may exist.
		if !client.OutcomeUnknown(err) {
			claim.release()
		}
		resp.Diagnostics.AddError("Could not create BYOC credential", r.createErrorDetail(ctx, spec, err))
		return
	}
	plan.refresh(connection)
	if token != "" {
		switch {
		case !listChecked:
			resp.Diagnostics.AddWarning("Could not check whether this connection already existed",
				fmt.Sprintf("The credential list was unavailable, so the provider cannot tell whether connection %s belongs to another configuration or to an interrupted apply. Verify it in the dashboard before relying on it.", connection.ID))
		case prelisted[connection.ID]:
			resp.Diagnostics.AddWarning("BYOC credential already existed",
				fmt.Sprintf("Connection %s existed before this create, so it belongs to another configuration or to an interrupted apply with the same creation_token. Destroying this resource deletes that connection for every configuration using it.", connection.ID))
		}
	}
	if plan.Kind.ValueString() == "custodial" && plan.Validate.ValueBool() {
		r.validate(ctx, &plan, &resp.Diagnostics)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// createKey names the idempotency key for a credential create. It is built only
// from the creation token and the non-secret identity: the server derives the
// connection id from this key and persists it, so config_json and credential_json
// must never reach it, directly or hashed.
func (r *byokCredentialResource) createKey(plan byokCredentialModel, spec client.ByokCredentialSpec) string {
	token := strings.TrimSpace(plan.CreationToken.ValueString())
	if token == "" {
		// No token: a fresh key per create, as before. A crash retry lands on
		// provider_account_already_connected (loud) and destroy-then-create always
		// works; nothing is ever shared by accident.
		return uuid.NewString()
	}
	return r.client.WriteKey("create-byoc-credential", token, spec.ProviderKey, spec.Label)
}

// createErrorDetail explains the loud duplicate. The API keeps one live
// connection per provider account, so a 409 here means an existing row already
// owns this account; adopting it silently would let a later destroy take another
// configuration's credential with it.
func (r *byokCredentialResource) createErrorDetail(ctx context.Context, spec client.ByokCredentialSpec, err error) string {
	var api *client.APIError
	if !errors.As(err, &api) {
		return err.Error()
	}
	if api.Code == "conflict" && strings.Contains(strings.ToLower(api.Detail), "connection key already used") {
		// The token names a key the API already spent, usually because this is a
		// replacement (every connection setting is replace-only) that kept its token.
		return "The creation_token was already used for this provider key and label, and the API keeps the deleted row's key. If this apply replaces the connection (for example a secret rotation), set a new creation_token and apply again. " + err.Error()
	}
	if api.Code != "provider_account_already_connected" {
		return err.Error()
	}
	message := "This provider account is already connected, which may be another configuration or an interrupted apply that committed before its state was written. " + err.Error()
	message += ". Ways out: import the existing connection (terraform import poolfuse_byok_credential.<name> <connection id>), or delete the unused connection in the dashboard and apply again. Creating the connection with a creation_token makes a crash retry replay instead of failing here."
	if id, ok := r.existingCredentialID(ctx, spec); ok {
		// The match is provider key and label only: the API does not expose which
		// provider account a connection belongs to, so the id may be another
		// account's. Say so instead of implying it is the right one.
		return message + fmt.Sprintf(" A live connection with this provider and label is %s, but that match ignores the provider account: confirm it is the account this configuration names before importing it.", id)
	}
	return message + " Find the connection id in the dashboard."
}

// liveCredentialIDs lists the tenant's live connections before a create.
func (r *byokCredentialResource) liveCredentialIDs(ctx context.Context) (map[string]bool, bool) {
	credentials, err := r.client.ListByokCredentials(ctx)
	if err != nil {
		return nil, false
	}
	ids := make(map[string]bool, len(credentials))
	for _, credential := range credentials {
		if credential.Status != "deleted" {
			ids[credential.ID] = true
		}
	}
	return ids, true
}

// ImportState adopts an existing connection by id. The read API returns only the
// identity and status, so the secret attributes are not recovered.
func (r *byokCredentialResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// ModifyPlan requires the create-only secrets when a new connection is planned.
// An imported connection has no state for them, so an existing resource may omit
// them and must not plan a replacement.
func (r *byokCredentialResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if !req.State.Raw.IsNull() {
		return
	}
	var plan byokCredentialModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !resp.Diagnostics.HasError() {
		plan.requireCreateSecrets(&resp.Diagnostics)
	}
}

// existingCredentialID finds the single live connection that matches this
// configuration, only to quote its id in the error. It never adopts the row.
func (r *byokCredentialResource) existingCredentialID(ctx context.Context, spec client.ByokCredentialSpec) (string, bool) {
	credentials, err := r.client.ListByokCredentials(ctx)
	if err != nil {
		return "", false
	}
	var found string
	for _, credential := range credentials {
		if credential.Status == "deleted" || credential.ProviderKey != spec.ProviderKey || credential.Label != spec.Label {
			continue
		}
		if found != "" {
			return "", false // ambiguous: do not guess
		}
		found = credential.ID
	}
	return found, found != ""
}

func (r *byokCredentialResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state byokCredentialModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	connection, err := r.client.GetByokCredentialByID(ctx, state.ID.ValueString())
	switch {
	case client.IsNotFound(err):
		resp.State.RemoveResource(ctx)
	case err != nil:
		resp.Diagnostics.AddError("Could not read BYOC credential", err.Error())
	default:
		state.refresh(connection)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}
}

func (r *byokCredentialResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan byokCredentialModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	var old byokCredentialModel
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Status, plan.ValidatedAt, plan.CreatedAt = old.Status, old.ValidatedAt, old.CreatedAt
	if plan.Kind.ValueString() == "custodial" && plan.Validate.ValueBool() && !old.Validate.ValueBool() {
		ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
		defer cancel()
		r.validate(ctx, &plan, &resp.Diagnostics)
	}
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *byokCredentialResource) validate(ctx context.Context, state *byokCredentialModel, diags *diag.Diagnostics) {
	id := state.ID.ValueString()
	validated, err := r.client.ValidateByokCredential(ctx, id, uuid.NewString())
	if err != nil {
		diags.AddError("Could not validate BYOC credential "+id, err.Error())
		return
	}
	state.refresh(validated)
}

func (r *byokCredentialResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state byokCredentialModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	id := state.ID.ValueString()
	err := r.client.DeleteByokCredential(ctx, id, r.client.WriteKey("byok-credential-delete", id))
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Could not delete BYOC credential", err.Error())
	}
}

func (m *byokCredentialModel) refresh(connection client.ByokCredential) {
	m.ID = types.StringValue(connection.ID)
	m.Status = types.StringValue(connection.Status)
	m.ValidatedAt = types.Int64PointerValue(connection.ValidatedAt)
	m.CreatedAt = types.Int64PointerValue(connection.CreatedAt)
	// The read API returns the identity but not the create-only secrets, so fill
	// what it does return; that is what lets an import plan cleanly.
	kind := connection.Kind
	if kind == "" {
		kind = "custodial" // metadata omits kind for the vault branch
	}
	for field, value := range map[*types.String]string{
		&m.ProviderKey: connection.ProviderKey, &m.Label: connection.Label, &m.Kind: kind,
	} {
		if (field.IsNull() || field.IsUnknown()) && value != "" {
			*field = types.StringValue(value)
		}
	}
}
