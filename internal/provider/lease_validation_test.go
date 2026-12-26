package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// These tests pin the parts of the lease contract that only the provider can
// decide: the schema validators Terraform runs through ValidateResourceConfig.
// `terraform test` (tests/ and examples/coder/*.tftest.hcl) cannot express them.
// Terraform attributes a diagnostic to a run block only when the diagnostic
// carries a check-rule origin (internal/moduletest/run.go in Terraform), and a
// provider validator diagnostic carries none, so `expect_failures` reports
// "Missing expected failure" instead of passing. Keeping them here means the
// lifetime bound, the decimal grammar and the token grammar still fail the build
// when a schema edit loosens them.

// leaseSchemaServer starts the provider through the real protocol server so the
// framework's own schema validation runs, without a Terraform binary and
// without credentials.
func leaseSchemaServer(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()
	servers, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	return servers
}

// leaseConfig builds a ValidateResourceConfig value from the provider's own
// schema, so an added attribute cannot silently drop it from the fixture: every
// attribute the caller does not set is null, exactly as an HCL block that omits
// it.
func leaseConfig(t *testing.T, servers tfprotov6.ProviderServer, values map[string]any) *tfprotov6.DynamicValue {
	t.Helper()
	schemas, err := servers.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	resourceSchema, ok := schemas.ResourceSchemas["poolfuse_byok_lease"]
	if !ok {
		t.Fatal("poolfuse_byok_lease schema missing")
	}
	declared := make(map[string]struct{}, len(resourceSchema.Block.Attributes))
	for _, attribute := range resourceSchema.Block.Attributes {
		declared[attribute.Name] = struct{}{}
	}
	for name := range values {
		if _, ok := declared[name]; !ok {
			t.Fatalf("attribute %q is not in the lease schema", name)
		}
	}
	objectType, ok := resourceSchema.ValueType().(tftypes.Object)
	if !ok {
		t.Fatal("the lease schema is not an object type")
	}
	attributes := objectType.AttributeTypes
	object := make(map[string]tftypes.Value, len(attributes))
	for name, attributeType := range attributes {
		value, ok := values[name]
		if !ok {
			object[name] = tftypes.NewValue(attributeType, nil)
			continue
		}
		object[name] = tftypes.NewValue(attributeType, value)
	}
	config, err := tfprotov6.NewDynamicValue(objectType, tftypes.NewValue(objectType, object))
	if err != nil {
		t.Fatalf("encode lease config: %v", err)
	}
	return &config
}

const testLeasePublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFakeKeyForTestsOnly0000000000000000"

// validLease is the smallest accepted lease: an explicit connection, the three
// placement values, one access method and a lifetime. Every case below starts
// from it and changes one attribute, so a rejection is attributable.
func validLease(overrides map[string]any) map[string]any {
	values := map[string]any{
		"credential_id":   "aaaaaaaa-1111-1111-1111-111111111111",
		"region":          "fsn1",
		"plan_id":         "cx22",
		"image_id":        "ubuntu-24.04",
		"ssh_public_keys": []tftypes.Value{tftypes.NewValue(tftypes.String, testLeasePublicKey)},
		"ttl_seconds":     int64(3600),
		"max_usd":         "0.50",
	}
	for name, value := range overrides {
		values[name] = value
	}
	return values
}

// leaseDiagnostics validates one configuration and returns its error text.
func leaseDiagnostics(t *testing.T, values map[string]any) string {
	t.Helper()
	servers := leaseSchemaServer(t)
	resp, err := servers.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: "poolfuse_byok_lease",
		Config:   leaseConfig(t, servers, values),
	})
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	var messages []string
	for _, d := range resp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			messages = append(messages, d.Summary+": "+d.Detail)
		}
	}
	return strings.Join(messages, "\n")
}

func requireLeaseError(t *testing.T, values map[string]any, want string) {
	t.Helper()
	if got := leaseDiagnostics(t, values); !strings.Contains(got, want) {
		t.Fatalf("expected a %q error, got %q", want, got)
	}
}

func requireLeaseAccepted(t *testing.T, values map[string]any) {
	t.Helper()
	if got := leaseDiagnostics(t, values); got != "" {
		t.Fatalf("expected the configuration to be accepted, got %q", got)
	}
}

// TestLeaseTTLSecondsBounds pins the lease API's lifetime window: 300 s (5
// minutes) to 2592000 s (30 days), inclusive. The same window is asserted for the
// "3h"/"720h" duration spelling in tests/lease_contract/ttl.tftest.hcl.
func TestLeaseTTLSecondsBounds(t *testing.T) {
	for _, seconds := range []int64{leaseMinTTLSeconds, 900, 3600, leaseMaxTTLSeconds} {
		requireLeaseAccepted(t, validLease(map[string]any{"ttl_seconds": seconds}))
	}
	for _, seconds := range []int64{leaseMinTTLSeconds - 1, leaseMaxTTLSeconds + 1, 0, -1} {
		requireLeaseError(t, validLease(map[string]any{"ttl_seconds": seconds}), "between 300 and 2592000")
	}
}

// TestLeaseMaxUSDGrammar pins max_usd as a decimal string with up to 10 whole
// digits and at most 6 fractional digits: the API stores the ceiling as integer
// micro-dollars, so a finer amount would be truncated.
func TestLeaseMaxUSDGrammar(t *testing.T) {
	for _, value := range []string{
		"0", "1", "0.5", "0.10", "10.000000",
		"9999999999.123456", // 10 whole digits, the 6 fractional digits the API keeps
		"0.123456000000",    // trailing zeros beyond 6 digits are still the same amount
	} {
		requireLeaseAccepted(t, validLease(map[string]any{"max_usd": value}))
	}
	for _, value := range []string{
		"", "abc", "-1.00", "1e3", "0.5 USD", "1,50", "1.2.3", "0.1.",
		"10000000000.0",         // 11 whole digits
		"00000000000.1",         // 11 whole digits of zeros
		"1.1234567890123456789", // 19 fractional digits
		" 0.10",                 // leading space
		"0.10\n",                // trailing newline
		"0x10",                  // not decimal
	} {
		requireLeaseError(t, validLease(map[string]any{"max_usd": value}), "decimal string")
	}
}

// TestLeaseMaxUSDPrecision pins the micro-dollar precision: the API stores the
// ceiling as integer micro-dollars and drops anything finer, so a value beyond 6
// fractional digits is rejected instead of silently recorded as written and then
// truncated on a later import.
func TestLeaseMaxUSDPrecision(t *testing.T) {
	for _, value := range []string{
		"0.1", "1", "1.5", "1.50", "0.123456", "12.000001",
		"1.1234560", "1.12345600", "9999999999.999999",
	} {
		requireLeaseAccepted(t, validLease(map[string]any{"max_usd": value}))
	}
	for _, value := range []string{
		"0.1234567", "1.1234561", "0.0000001", "9999999999.1234567",
	} {
		requireLeaseError(t, validLease(map[string]any{"max_usd": value}), "at most 6 decimal places")
	}
}

// TestLeaseCreationTokenGrammar pins the optional override token: 8–128 letters,
// digits, or . _ : - , starting with a letter or digit. Generating the default is
// covered by ux_test.go and the acceptance suite; this is the grammar the schema
// enforces on a written one.
func TestLeaseCreationTokenGrammar(t *testing.T) {
	for _, value := range []string{
		"lease-2026-abc", "c3d4e5f6a7b84c9d8e0f1a2b3c4d5e6f", "a.b_c:d-e", strings.Repeat("a", 128),
	} {
		requireLeaseAccepted(t, validLease(map[string]any{"creation_token": value}))
	}
	for _, value := range []string{
		"t0k3n", strings.Repeat("a", 129), "lease 2026", "lease/2026", "-lease-2026", "lease@2026",
	} {
		requireLeaseError(t, validLease(map[string]any{"creation_token": value}), "Use 8 to 128")
	}
}

// TestLeasePasswordFormat pins the password grammar: 24 characters from
// A–Z, a–z, 0–9, and !@#$%^&*. (Whether a password is required at all is a plan
// rule, covered by TestLeaseRequiresInitialAccess.)
func TestLeasePasswordFormat(t *testing.T) {
	key := []tftypes.Value{tftypes.NewValue(tftypes.String, testLeasePublicKey)}
	requireLeaseAccepted(t, validLease(map[string]any{"password": "abcdefghijklmnopqrstuvwx", "ssh_public_keys": nil}))
	requireLeaseAccepted(t, validLease(map[string]any{"ssh_keys": key, "ssh_public_keys": nil}))
	for _, value := range []string{
		"short", strings.Repeat("a", 23), strings.Repeat("a", 25),
		"abcdefghijklmnopqrstuvw ", // 24 characters, space is not in the allowed set
		"abcdefghijklmnopqrstuvw-", // 24 characters, hyphen is not in the allowed set
	} {
		requireLeaseError(t, validLease(map[string]any{"password": value, "ssh_public_keys": nil}), "24 characters")
	}
}

// TestLeaseRequiresInitialAccess pins "exactly one of ssh_public_keys/ssh_keys or
// password" where the rule actually lives: the plan, not the schema. There is no
// validator for it, so only a plan-level test fails when the guard is deleted.
func TestLeaseRequiresInitialAccess(t *testing.T) {
	keys := types.ListValueMust(types.StringType, []attr.Value{types.StringValue(testLeasePublicKey)})
	withoutAccess := func(mutate func(*byokLeaseModel)) func(t *testing.T) {
		return func(t *testing.T) {
			config := leaseCreateConfig()
			config.SSHPublicKeys = types.ListNull(types.StringType)
			config.Password = types.StringNull()
			mutate(&config)
			_, diags := planLeaseForTest(t, config, newFakePrivateState(), true, nil)
			if !diags.HasError() || !strings.Contains(diags.Errors()[0].Summary(), "Initial server access required") {
				t.Fatalf("expected the initial-access diagnostic, got %v", diags)
			}
			// A create-shaped plan is either a first create or the create half
			// of a replacement: both need access in the configuration, and the
			// message must say so.
			want := "This change creates a new server (replacement), which needs initial access: configure exactly one of ssh_public_keys/ssh_keys or password."
			if !strings.Contains(diags.Errors()[0].Detail(), want) {
				t.Errorf("initial-access detail = %q, want it to contain %q", diags.Errors()[0].Detail(), want)
			}
		}
	}
	for name, test := range map[string]func(*testing.T){
		// A lease with neither would have no way in.
		"neither keys nor password": withoutAccess(func(*byokLeaseModel) {}),
		"both keys and password": withoutAccess(func(config *byokLeaseModel) {
			config.SSHPublicKeys = keys
			config.Password = types.StringValue("abcdefghijklmnopqrstuvwx")
		}),
	} {
		t.Run(name, test)
	}
	for name, mutate := range map[string]func(*byokLeaseModel){
		"ssh_public_keys": func(config *byokLeaseModel) { config.SSHPublicKeys = keys },
		"ssh_keys": func(config *byokLeaseModel) {
			config.SSHPublicKeys = types.ListNull(types.StringType)
			config.SSHKeys = keys
		},
		"password": func(config *byokLeaseModel) {
			config.SSHPublicKeys = types.ListNull(types.StringType)
			config.Password = types.StringValue("abcdefghijklmnopqrstuvwx")
		},
	} {
		t.Run(name+" is accepted", func(t *testing.T) {
			config := leaseCreateConfig()
			config.SSHPublicKeys = types.ListNull(types.StringType)
			config.Password = types.StringNull()
			mutate(&config)
			_, diags := planLeaseForTest(t, config, newFakePrivateState(), true, nil)
			if diags.HasError() {
				t.Fatalf("one access method was rejected: %v", diags)
			}
		})
	}
}

// TestLeasePlacementRequired pins the required placement values at plan time.
// The attributes are Optional+Computed, so an unconfigured spelling reaches the
// plan as unknown and a null plan value never proves the omission: the check has
// to read the configuration.
func TestLeasePlacementRequired(t *testing.T) {
	config := leaseCreateConfig()
	config.PlanID, config.ServerType, config.Size, config.Plan = types.StringNull(), types.StringNull(), types.StringNull(), types.StringNull()
	config.ImageID, config.Image = types.StringNull(), types.StringNull()
	config.Region, config.Location = types.StringNull(), types.StringNull()
	// The shape Terraform builds: unconfigured Optional+Computed values are
	// unknown, not null.
	plan := byokLeaseModel{
		PlanID: types.StringUnknown(), ImageID: types.StringUnknown(), Region: types.StringUnknown(),
		byokAccessModel: byokAccessModel{SSHPublicKeys: types.ListNull(types.StringType)},
		SSHKeys:         types.ListNull(types.StringType),
		Labels:          types.MapNull(types.StringType),
	}
	var diags diag.Diagnostics
	r := &byokLeaseResource{}
	r.planLease(context.Background(), &plan, config, newFakePrivateState(), true, &diags)
	text := ""
	for _, d := range diags.Errors() {
		text += d.Summary() + ": " + d.Detail() + "\n"
	}
	for _, want := range []string{"Lease plan required", "Lease image required", "Lease location required"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected a %q diagnostic, got %q", want, text)
		}
	}

	// Each native alias satisfies its canonical attribute.
	config.ServerType = types.StringValue("cpx22")
	config.Image = types.StringValue("debian-13")
	config.Location = types.StringValue("fsn1")
	_, diags = planLeaseForTest(t, config, newFakePrivateState(), true, nil)
	if diags.HasError() {
		t.Fatalf("native aliases were not accepted: %v", diags)
	}
}
