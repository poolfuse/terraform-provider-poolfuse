package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

// These tests pin the plan behaviour of an imported lease through the real
// protocol server: Terraform calls ImportState, then Read, then ModifyPlan, and
// only the last two decide whether a live lease survives. A provider bug here
// destroys a billable server, so the assertions are about the RequiresReplace
// paths Terraform receives, not only about the model the provider computes.

const planTestLeaseID = "lease-import-plan-1"

// leaseImportPlanServer serves one running lease for the import/plan pair.
func leaseImportPlanServer(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()
	return frameworkCredentialServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/byok/leases/"+planTestLeaseID {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(planTestLeaseID, "running", stringPtr("instance-9"), false))
	}, &atomic.Int32{})
}

func leaseResourceSchema(t *testing.T, servers tfprotov6.ProviderServer) *tfprotov6.Schema {
	t.Helper()
	schemas, err := servers.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	resourceSchema, ok := schemas.ResourceSchemas["poolfuse_byok_lease"]
	if !ok {
		t.Fatal("poolfuse_byok_lease schema missing")
	}
	return resourceSchema
}

// importedLeaseState is the state Terraform holds right after `terraform import`:
// the import RPC plus the Read that follows it.
func importedLeaseState(t *testing.T, servers tfprotov6.ProviderServer) *tfprotov6.DynamicValue {
	t.Helper()
	imported, err := servers.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "poolfuse_byok_lease",
		ID:       planTestLeaseID,
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	for _, d := range imported.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("import error: %s: %s", d.Summary, d.Detail)
		}
	}
	if len(imported.ImportedResources) != 1 || imported.ImportedResources[0].State == nil {
		t.Fatalf("import returned %d resources", len(imported.ImportedResources))
	}
	read, err := servers.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName:     "poolfuse_byok_lease",
		CurrentState: imported.ImportedResources[0].State,
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	for _, d := range read.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("read error: %s: %s", d.Summary, d.Detail)
		}
	}
	return read.NewState
}

// proposedNewState emulates the value Terraform sends as ProposedNewState for a
// flat resource: a configured attribute wins, and an unset one keeps its
// recorded value when the provider may compute it.
func proposedNewState(t *testing.T, resourceSchema *tfprotov6.Schema, prior, config *tfprotov6.DynamicValue) *tfprotov6.DynamicValue {
	t.Helper()
	objectType, ok := resourceSchema.ValueType().(tftypes.Object)
	if !ok {
		t.Fatal("the lease schema is not an object type")
	}
	priorFields := objectFields(t, prior, objectType)
	configFields := objectFields(t, config, objectType)
	computed := make(map[string]bool, len(resourceSchema.Block.Attributes))
	for _, attribute := range resourceSchema.Block.Attributes {
		computed[attribute.Name] = attribute.Computed
	}
	proposed := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
	for name := range objectType.AttributeTypes {
		proposed[name] = configFields[name]
		if computed[name] && configFields[name].IsNull() {
			proposed[name] = priorFields[name]
		}
	}
	value, err := tfprotov6.NewDynamicValue(objectType, tftypes.NewValue(objectType, proposed))
	if err != nil {
		t.Fatalf("encode proposed new state: %v", err)
	}
	return &value
}

// planLeaseChange plans one configuration against the given prior state and
// returns the protocol response. values uses the shape of leaseConfig: the Go
// value of each configured attribute, with every omitted one left unset, as an
// HCL block that omits it.
func planLeaseChange(t *testing.T, servers tfprotov6.ProviderServer, resourceSchema *tfprotov6.Schema, prior *tfprotov6.DynamicValue, values map[string]any) *tfprotov6.PlanResourceChangeResponse {
	t.Helper()
	config := leaseConfig(t, servers, values)
	resp, err := servers.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "poolfuse_byok_lease",
		PriorState:       prior,
		ProposedNewState: proposedNewState(t, resourceSchema, prior, config),
		Config:           config,
	})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	for _, d := range resp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("plan error: %s: %s", d.Summary, d.Detail)
		}
	}
	return resp
}

func requiresReplace(resp *tfprotov6.PlanResourceChangeResponse, attribute string) bool {
	for _, replaced := range resp.RequiresReplace {
		for _, step := range replaced.Steps() {
			if name, ok := step.(tftypes.AttributeName); ok && string(name) == attribute {
				return true
			}
		}
	}
	return false
}

// importedLeaseConfig is the configuration a user writes for a lease it
// imported: the placement and lifetime the read API returned, plus the values
// the create consumed and the read API cannot return. max_usd is spelled the way
// the templates spell it; the API returns it as a canonical decimal.
func importedLeaseConfig() map[string]any {
	return map[string]any{
		"credential_id": "aaaaaaaa-1111-1111-1111-111111111111",
		"plan_id":       "cx22",
		"image_id":      "42",
		"region":        "fsn1",
		"ttl_seconds":   int64(3600),
		"max_usd":       "1.00",
		"labels":        map[string]tftypes.Value{"env": tftypes.NewValue(tftypes.String, "test")},
		"ssh_public_keys": []tftypes.Value{
			tftypes.NewValue(tftypes.String, testLeasePublicKey),
		},
	}
}

func withValue(values map[string]any, name string, value any) map[string]any {
	changed := make(map[string]any, len(values))
	for key, original := range values {
		changed[key] = original
	}
	changed[name] = value
	return changed
}

func sshKeyList(keys ...string) []tftypes.Value {
	values := make([]tftypes.Value, 0, len(keys))
	for _, key := range keys {
		values = append(values, tftypes.NewValue(tftypes.String, key))
	}
	return values
}

// TestByokLeaseImportPlanKeepsLease is the property behind the Coder templates:
// import a live lease, then plan the configuration that created it. Neither the
// API's canonical decimal for max_usd ("1" for "1.00") nor the initial access
// the read API never returns may force a destroy-and-create of a running,
// billable lease.
func TestByokLeaseImportPlanKeepsLease(t *testing.T) {
	servers := leaseImportPlanServer(t)
	resourceSchema := leaseResourceSchema(t, servers)
	prior := importedLeaseState(t, servers)
	resp := planLeaseChange(t, servers, resourceSchema, prior, importedLeaseConfig())
	if len(resp.RequiresReplace) != 0 {
		t.Fatalf("import then plan replaces the live lease: %v", resp.RequiresReplace)
	}
	planned := decodeState(t, resourceSchema.ValueType(), resp.PlannedState)
	if got := planned["max_usd"]; got != "1.00" {
		t.Errorf("planned max_usd = %v, want the configured spelling 1.00", got)
	}
	keys := []any{testLeasePublicKey}
	if got := planned["ssh_public_keys"]; !reflect.DeepEqual(got, keys) {
		t.Errorf("planned ssh_public_keys = %v, want %v", got, keys)
	}
}

// TestByokLeasePlanChangedMaxUSDReplaces pins the ForceNew contract of the
// create-only ceiling: a known different amount is a replacement, and the plan
// says so ("forces replacement"), so the apply destroys and creates instead of
// attempting an in-place update the API cannot perform.
func TestByokLeasePlanChangedMaxUSDReplaces(t *testing.T) {
	servers := leaseImportPlanServer(t)
	resourceSchema := leaseResourceSchema(t, servers)
	prior := importedLeaseState(t, servers)
	resp := planLeaseChange(t, servers, resourceSchema, prior, withValue(importedLeaseConfig(), "max_usd", "2.00"))
	if !requiresReplace(resp, "max_usd") {
		t.Fatalf("a different max_usd did not plan a replacement: %v", resp.RequiresReplace)
	}
	if planned := decodeState(t, resourceSchema.ValueType(), resp.PlannedState); planned["max_usd"] != "2.00" {
		t.Errorf("planned max_usd = %v, want the configured 2.00", planned["max_usd"])
	}
}

// TestByokLeasePlanUnknownMaxUSDReplaces pins the unknown half of the same
// contract. An amount Terraform only learns during apply cannot be compared, and
// the plan must not claim an in-place update it cannot perform: the ceiling is
// accepted only at creation, so an unknown amount plans a replacement, exactly as
// the framework's RequiresReplace modifier treats an unknown value. The apply then
// destroys and creates, and the create records the amount the dependency
// produced, so no pass has to change an action Terraform already planned.
func TestByokLeasePlanUnknownMaxUSDReplaces(t *testing.T) {
	servers := leaseImportPlanServer(t)
	resourceSchema := leaseResourceSchema(t, servers)
	prior := importedLeaseState(t, servers)

	resp := planLeaseChange(t, servers, resourceSchema, prior, withValue(importedLeaseConfig(), "max_usd", tftypes.UnknownValue))
	if !requiresReplace(resp, "max_usd") {
		t.Fatalf("an unknown max_usd planned an in-place update: %v", resp.RequiresReplace)
	}
	objectType := resourceSchema.ValueType().(tftypes.Object)
	if planned := objectFields(t, resp.PlannedState, objectType); planned["max_usd"].IsKnown() {
		t.Errorf("planned max_usd = %v, want the unknown the configuration carries", planned["max_usd"])
	}
}

// TestByokLeasePlanEqualSpellingMaxUSDKeepsLease pins the decimal comparison: the
// API returns the accepted ceiling as a canonical decimal ("1"), the configuration
// may spell the same amount another way ("1.00"), and that is the same ceiling.
// It is never a replacement; the plan records the configured spelling and the
// in-place update adopts it, so the next plan compares equal.
func TestByokLeasePlanEqualSpellingMaxUSDKeepsLease(t *testing.T) {
	servers := leaseImportPlanServer(t)
	resourceSchema := leaseResourceSchema(t, servers)
	prior := withStateAttribute(t, resourceSchema, importedLeaseState(t, servers), "max_usd", "1")

	resp := planLeaseChange(t, servers, resourceSchema, prior, withValue(importedLeaseConfig(), "max_usd", "1.00"))
	if len(resp.RequiresReplace) != 0 {
		t.Fatalf("a decimal-equal ceiling planned a replacement: %v", resp.RequiresReplace)
	}
	if planned := decodeState(t, resourceSchema.ValueType(), resp.PlannedState); planned["max_usd"] != "1.00" {
		t.Errorf("planned max_usd = %v, want the configured spelling 1.00 recorded in place", planned["max_usd"])
	}
}

// TestByokLeasePlanOmittedMaxUSDKeepsRecorded pins that omitting the ceiling is not
// a change either: the attribute is computed, so the recorded amount stays.
func TestByokLeasePlanOmittedMaxUSDKeepsRecorded(t *testing.T) {
	servers := leaseImportPlanServer(t)
	resourceSchema := leaseResourceSchema(t, servers)
	prior := importedLeaseState(t, servers)

	config := importedLeaseConfig()
	delete(config, "max_usd")
	resp := planLeaseChange(t, servers, resourceSchema, prior, config)
	if len(resp.RequiresReplace) != 0 {
		t.Fatalf("omitting max_usd planned a replacement: %v", resp.RequiresReplace)
	}
	if planned := decodeState(t, resourceSchema.ValueType(), resp.PlannedState); planned["max_usd"] != "1.00" {
		t.Errorf("planned max_usd = %v, want the recorded 1.00 kept", planned["max_usd"])
	}
}

// TestByokLeasePlanChangedSSHKeysReplaces pins that adoption is limited to a
// lease with no recorded access: once Terraform records the keys, changing them
// replaces the lease, because the API installs them only at creation.
func TestByokLeasePlanChangedSSHKeysReplaces(t *testing.T) {
	servers := leaseImportPlanServer(t)
	resourceSchema := leaseResourceSchema(t, servers)
	prior := importedLeaseState(t, servers)

	// Imported access must be adopted, not replaced.
	resp := planLeaseChange(t, servers, resourceSchema, prior, importedLeaseConfig())
	if requiresReplace(resp, "ssh_public_keys") {
		t.Fatalf("unrecorded access replaced the lease: %v", resp.RequiresReplace)
	}

	// Record the keys the way the adoption apply does, then change them.
	recorded := withStateAttribute(t, resourceSchema, prior, "ssh_public_keys", sshKeyList(testLeasePublicKey))
	other := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOtherKeyForTestsOnly00000000000000"
	changed := planLeaseChange(t, servers, resourceSchema, recorded,
		withValue(importedLeaseConfig(), "ssh_public_keys", sshKeyList(other)))
	if !requiresReplace(changed, "ssh_public_keys") {
		t.Fatalf("changed recorded access did not require replacement: %v", changed.RequiresReplace)
	}

	// The native alias is the same access: switching spelling with different
	// keys must replace too, not silently record keys the API never installed.
	switchedConfig := importedLeaseConfig()
	delete(switchedConfig, "ssh_public_keys")
	switched := planLeaseChange(t, servers, resourceSchema, recorded,
		withValue(switchedConfig, "ssh_keys", sshKeyList(other)))
	if !requiresReplace(switched, "ssh_keys") && !requiresReplace(switched, "ssh_public_keys") {
		t.Fatalf("a different key under the alias spelling did not require replacement: %v", switched.RequiresReplace)
	}
}

// objectFields decodes a dynamic object value into its attribute values.
func objectFields(t *testing.T, value *tfprotov6.DynamicValue, objectType tftypes.Object) map[string]tftypes.Value {
	t.Helper()
	decoded, err := value.Unmarshal(objectType)
	if err != nil {
		t.Fatalf("decode object: %v", err)
	}
	var fields map[string]tftypes.Value
	if err := decoded.As(&fields); err != nil {
		t.Fatalf("decode object fields: %v", err)
	}
	return fields
}

func withStateAttribute(t *testing.T, resourceSchema *tfprotov6.Schema, state *tfprotov6.DynamicValue, name string, value any) *tfprotov6.DynamicValue {
	t.Helper()
	objectType, ok := resourceSchema.ValueType().(tftypes.Object)
	if !ok {
		t.Fatal("the lease schema is not an object type")
	}
	fields := objectFields(t, state, objectType)
	fields[name] = tftypes.NewValue(objectType.AttributeTypes[name], value)
	next, err := tfprotov6.NewDynamicValue(objectType, tftypes.NewValue(objectType, fields))
	if err != nil {
		t.Fatalf("encode state: %v", err)
	}
	return &next
}

// TestByokLeaseUpdateAdoptsImportedAccess pins what the in-place update after an
// import records: the configured access and the configured spelling of max_usd,
// with nothing sent to the API. Without it a plan that shows no replacement
// would still fail at apply, which is exactly the difference between "no
// destroy" and "usable".
func TestByokLeaseUpdateAdoptsImportedAccess(t *testing.T) {
	r := &byokLeaseResource{}
	sch := schemaFor(t, r)
	prior := leaseStateModel(planTestLeaseID, "running")
	prior.MaxUSD = types.StringValue("1")
	prior.CredentialID = types.StringValue("aaaaaaaa-1111-1111-1111-111111111111")
	prior.PlanID = types.StringValue("cx22")
	prior.ImageID = types.StringValue("42")
	prior.Region = types.StringValue("fsn1")
	prior.TTLSeconds = types.Int64Value(3600)
	state := stateFor(t, sch, prior)

	planned := prior
	planned.MaxUSD = types.StringValue("1.00")
	planned.SSHPublicKeys = types.ListValueMust(types.StringType, []attr.Value{types.StringValue(testLeasePublicKey)})

	resp := resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{State: state, Plan: planFor(t, sch, planned)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("adopting imported access failed: %v", resp.Diagnostics)
	}
	var got byokLeaseModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.MaxUSD.ValueString() != "1.00" {
		t.Errorf("max_usd = %q, want the configured spelling 1.00", got.MaxUSD.ValueString())
	}
	if !got.SSHPublicKeys.Equal(planned.SSHPublicKeys) {
		t.Errorf("ssh_public_keys = %v, want the configured keys", got.SSHPublicKeys)
	}

	// Anything else is not an update the lease API can apply.
	realChange := planned
	realChange.PlanID = types.StringValue("cx42")
	resp = resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{State: state, Plan: planFor(t, sch, realChange)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("an in-place change of a create-only attribute was accepted")
	}
}

// TestByokLeasePlanPasswordAdoptionAndReplacement pins the password half of the
// adoption rule: a lease with no recorded access adopts the configured password
// in place, and once the password is recorded a different value replaces the
// lease, because the API accepts it only at creation.
func TestByokLeasePlanPasswordAdoptionAndReplacement(t *testing.T) {
	servers := leaseImportPlanServer(t)
	resourceSchema := leaseResourceSchema(t, servers)
	prior := importedLeaseState(t, servers)

	const firstPassword = "abcdefghijklmnopqrstuvwx"
	const secondPassword = "abcdefghijklmnopqrstuvwy"
	config := importedLeaseConfig()
	delete(config, "ssh_public_keys")

	// Imported access must be adopted, not replaced.
	passwordConfig := withValue(config, "password", firstPassword)
	resp := planLeaseChange(t, servers, resourceSchema, prior, passwordConfig)
	if requiresReplace(resp, "password") {
		t.Fatalf("an unrecorded password replaced the lease: %v", resp.RequiresReplace)
	}
	planned := decodeState(t, resourceSchema.ValueType(), resp.PlannedState)
	if got := planned["password"]; got != firstPassword {
		t.Errorf("planned password = %v, want the configured value", got)
	}

	// Once the password is recorded, a different one replaces the lease.
	recorded := withStateAttribute(t, resourceSchema, prior, "password", firstPassword)
	changed := planLeaseChange(t, servers, resourceSchema, recorded, withValue(passwordConfig, "password", secondPassword))
	if !requiresReplace(changed, "password") {
		t.Fatalf("changing a recorded password did not require replacement: %v", changed.RequiresReplace)
	}
}

// TestByokLeaseUpdateAdoptsImportedPassword pins the apply half of the password
// adoption: recording it must not contact the API, because the password was
// installed at creation and the lease API has no route that changes it.
func TestByokLeaseUpdateAdoptsImportedPassword(t *testing.T) {
	var requests int
	r := &byokLeaseResource{client: unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		t.Errorf("adopting an imported password called the API: %s %s", r.Method, r.URL)
	})}
	sch := schemaFor(t, r)
	prior := leaseStateModel(planTestLeaseID, "running")
	prior.MaxUSD = types.StringValue("1.00")
	prior.CredentialID = types.StringValue("aaaaaaaa-1111-1111-1111-111111111111")
	prior.PlanID = types.StringValue("cx22")
	prior.ImageID = types.StringValue("42")
	prior.Region = types.StringValue("fsn1")
	prior.TTLSeconds = types.Int64Value(3600)
	state := stateFor(t, sch, prior)

	const password = "abcdefghijklmnopqrstuvwx"
	planned := prior
	planned.Password = types.StringValue(password)

	resp := resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{State: state, Plan: planFor(t, sch, planned)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("adopting the imported password failed: %v", resp.Diagnostics)
	}
	if requests != 0 {
		t.Fatalf("adopting the imported password made %d API requests", requests)
	}
	var got byokLeaseModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if !got.Password.Equal(types.StringValue(password)) {
		t.Errorf("password was not recorded in state: %v", got.Password)
	}

	// Changing it afterwards is a replacement, never an in-place update: the
	// recorded state has the password, so the update may not adopt a new one.
	recorded := prior
	recorded.Password = types.StringValue(password)
	recordedState := stateFor(t, sch, recorded)
	changed := recorded
	changed.Password = types.StringValue("abcdefghijklmnopqrstuvwy")
	resp = resource.UpdateResponse{State: recordedState}
	r.Update(context.Background(), resource.UpdateRequest{State: recordedState, Plan: planFor(t, sch, changed)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("an in-place change of a recorded password was accepted")
	}
}

// TestSameUSD pins the decimal semantics behind the max_usd checks.
func TestSameUSD(t *testing.T) {
	equal := [][2]string{{"1", "1"}, {"1", "1.0"}, {"1.00", "1"}, {"0.50", "0.5"}, {"0.500", "0.50"}, {"10", "010"}}
	for _, pair := range equal {
		if !sameUSD(types.StringValue(pair[0]), types.StringValue(pair[1])) {
			t.Errorf("sameUSD(%q, %q) = false, want true", pair[0], pair[1])
		}
	}
	for _, pair := range [][2]string{{"1", "1.1"}, {"1", "2"}, {"0.5", "0.05"}, {"100", "10"}} {
		if sameUSD(types.StringValue(pair[0]), types.StringValue(pair[1])) {
			t.Errorf("sameUSD(%q, %q) = true, want false", pair[0], pair[1])
		}
	}
	if sameUSD(types.StringNull(), types.StringValue("1")) || sameUSD(types.StringValue("1"), types.StringNull()) {
		t.Error("an unset ceiling matched a recorded one")
	}
	if !sameUSD(types.StringNull(), types.StringNull()) {
		t.Error("two unset ceilings did not match")
	}
}

// TestByokLeaseUpdateRejectsChangedMaxUSD is defence in depth. maxUSDPlanModifier
// plans a replacement for a different ceiling, so Update should never see one; if
// it does (a plan built without the modifier, or a future regression), recording
// an amount the lease does not have would be a silent lie, and the refusal names
// both amounts and the -replace command instead. Every branch below leaves state
// untouched and makes no API call.
func TestByokLeaseUpdateRejectsChangedMaxUSD(t *testing.T) {
	r := &byokLeaseResource{client: unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a refused ceiling change called the API: %s %s", r.Method, r.URL)
	})}
	sch := schemaFor(t, r)
	prior := leaseStateModel(planTestLeaseID, "running")
	prior.MaxUSD = types.StringValue("1.00")
	state := stateFor(t, sch, prior)

	// The apply decides, not the plan, when the configuration only becomes known
	// during apply: the planned value is still unknown here.
	failed := prior
	failed.MaxUSD = types.StringUnknown()
	failedConfig := prior
	failedConfig.MaxUSD = types.StringValue("2.00")
	resp := resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{
		State:  state,
		Plan:   planFor(t, sch, failed),
		Config: configFor(t, sch, failedConfig),
	}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a max_usd that became known during apply was recorded in place")
	}
	err := resp.Diagnostics.Errors()[0]
	text := err.Summary() + ": " + err.Detail()
	for _, want := range []string{
		"max_usd changed to 2.00 but this lease was created with 1.00",
		"max_usd is fixed at create",
		"Nothing was changed",
		"-replace=<address>",
		"restore 1.00",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("diagnostic does not contain %q: %s", want, text)
		}
	}
	var unchanged byokLeaseModel
	if diags := resp.State.Get(context.Background(), &unchanged); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got := unchanged.MaxUSD.ValueString(); got != "1.00" {
		t.Errorf("refused update recorded max_usd = %q, want the recorded 1.00", got)
	}

	// The same unknown plan with a decimal-equal configuration is the ordinary
	// computed refresh: it must record the configured spelling and succeed.
	equalConfig := prior
	equalConfig.MaxUSD = types.StringValue("1.0")
	resp = resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{
		State:  state,
		Plan:   planFor(t, sch, failed),
		Config: configFor(t, sch, equalConfig),
	}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("a decimal-equal ceiling failed the update: %v", resp.Diagnostics)
	}
	var adopted byokLeaseModel
	if diags := resp.State.Get(context.Background(), &adopted); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got := adopted.MaxUSD.ValueString(); got != "1.0" {
		t.Errorf("max_usd = %q, want the configured spelling 1.0", got)
	}

	// An omitted configuration is truly null (not the recorded amount): the plan
	// leaves the computed value unknown, and the update keeps the recorded one
	// instead of treating the silence as a change.
	omitted := prior
	omitted.MaxUSD = types.StringNull()
	resp = resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{
		State:  state,
		Plan:   planFor(t, sch, failed),
		Config: configFor(t, sch, omitted),
	}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("an omitted ceiling failed the update: %v", resp.Diagnostics)
	}
	if diags := resp.State.Get(context.Background(), &adopted); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got := adopted.MaxUSD.ValueString(); got != "1.00" {
		t.Errorf("max_usd = %q, want the recorded 1.00", got)
	}
}

// TestByokLeasePlanRemovingAccessKeepsLease is finding 4: the initial access is
// create-only and the read API never returns it, so dropping password or
// ssh_public_keys from an existing lease's configuration must not replace the
// running server. A genuinely different value still replaces, which the tests
// above pin.
func TestByokLeasePlanRemovingAccessKeepsLease(t *testing.T) {
	servers := leaseImportPlanServer(t)
	resourceSchema := leaseResourceSchema(t, servers)
	prior := importedLeaseState(t, servers)

	// Removing a recorded password.
	const password = "abcdefghijklmnopqrstuvwx"
	passwordRecorded := withStateAttribute(t, resourceSchema, prior, "password", password)
	withoutAccess := importedLeaseConfig()
	delete(withoutAccess, "ssh_public_keys")
	resp := planLeaseChange(t, servers, resourceSchema, passwordRecorded, withoutAccess)
	if len(resp.RequiresReplace) != 0 {
		t.Fatalf("removing password replaced the live lease: %v", resp.RequiresReplace)
	}
	if planned := decodeState(t, resourceSchema.ValueType(), resp.PlannedState); planned["password"] != password {
		t.Errorf("planned password = %v, want the recorded value kept", planned["password"])
	}

	// Removing recorded SSH keys, the spelling that already behaved this way.
	keysRecorded := withStateAttribute(t, resourceSchema, prior, "ssh_public_keys", sshKeyList(testLeasePublicKey))
	resp = planLeaseChange(t, servers, resourceSchema, keysRecorded, withoutAccess)
	if len(resp.RequiresReplace) != 0 {
		t.Fatalf("removing ssh_public_keys replaced the live lease: %v", resp.RequiresReplace)
	}
	keys := []any{testLeasePublicKey}
	if planned := decodeState(t, resourceSchema.ValueType(), resp.PlannedState); !reflect.DeepEqual(planned["ssh_public_keys"], keys) {
		t.Errorf("planned ssh_public_keys = %v, want the recorded keys kept", planned["ssh_public_keys"])
	}
}

// fakeTenantClient serves one handler through the signed client as the tenant
// fakeByokAPI expects, for unit tests that drive a whole create without the CLI.
func fakeTenantClient(t *testing.T, handler http.Handler) *client.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	c, err := client.New(server.URL, "fake-key", "unit-secret")
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return c
}

// TestByokLeaseCreateSendsConfiguredMaxUSD is finding M18: a create sends the
// ceiling the configuration names, never the ceiling recorded for the lease a
// replacement replaces. Terraform plans the recorded value as unknown in the
// common case, but the create-time contract cannot depend on that: the plan may
// carry the recorded amount, and sending it would bill a ceiling the user never
// configured for the new lease.
func TestByokLeaseCreateSendsConfiguredMaxUSD(t *testing.T) {
	var specs []client.ByokLeaseSpec
	f := &fakeByokAPI{t: t, credentials: map[string]client.ByokCredential{}}
	f.checkLease = func(spec client.ByokLeaseSpec) { specs = append(specs, spec) }
	r := &byokLeaseResource{client: fakeTenantClient(t, f)}
	sch := schemaFor(t, r)

	plan := byokLeaseModel{
		CreationToken: types.StringValue("6424e436-5c0d-4c65-840f-40388e78c572"),
		CredentialID:  types.StringValue(byokRelayID), PlanID: types.StringValue("cx23"),
		ImageID: types.StringValue("43"), Region: types.StringValue("fsn1"),
		TTLSeconds: types.Int64Value(900),
		// What a replacement plan can carry: the ceiling of the lease being
		// replaced.
		MaxUSD:   types.StringValue("1.00"),
		Hostname: types.StringValue("byok-lease"),
		SSHKeys:  types.ListNull(types.StringType), Labels: types.MapNull(types.StringType),
		byokAccessModel: byokAccessModel{SSHPublicKeys: types.ListNull(types.StringType), Password: types.StringValue("abcdefghijklmnopqrstuvwx")},
	}
	// The configuration omits max_usd.
	config := plan
	config.MaxUSD = types.StringNull()

	resp := resource.CreateResponse{State: stateFor(t, sch, plan)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, plan), Config: configFor(t, sch, config)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	if len(specs) != 1 {
		t.Fatalf("created %d leases, want 1", len(specs))
	}
	if specs[0].MaxUSD != "" {
		t.Errorf("create sent max_usd = %q for a configuration that omits it", specs[0].MaxUSD)
	}
}
