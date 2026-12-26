package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

// fakePrivateState stands in for the framework's private-state container, which
// is an internal type, so the plan helpers can be tested directly.
type fakePrivateState struct{ values map[string][]byte }

func newFakePrivateState() *fakePrivateState { return &fakePrivateState{values: map[string][]byte{}} }

func (f *fakePrivateState) GetKey(_ context.Context, key string) ([]byte, diag.Diagnostics) {
	return f.values[key], nil
}

func (f *fakePrivateState) SetKey(_ context.Context, key string, value []byte) diag.Diagnostics {
	// The framework deletes a key when it is set to an empty value.
	if len(value) == 0 {
		delete(f.values, key)
		return nil
	}
	f.values[key] = value
	return nil
}

func (f *fakePrivateState) token(t *testing.T) string {
	t.Helper()
	raw, ok := f.values[creationTokenPrivateKey]
	if !ok {
		t.Fatal("no creation token in private state")
	}
	var token string
	if err := json.Unmarshal(raw, &token); err != nil {
		t.Fatalf("private token is not a JSON string: %v (%q)", err, raw)
	}
	return token
}

// leaseCreateConfig is the minimal configuration with no native aliases.
func leaseCreateConfig() byokLeaseModel {
	return byokLeaseModel{
		CredentialID: types.StringValue(byokRelayID),
		PlanID:       types.StringValue("cx22"),
		ImageID:      types.StringValue("ubuntu-24.04"),
		Region:       types.StringValue("fsn1"),
		TTLSeconds:   types.Int64Value(900),
		byokAccessModel: byokAccessModel{
			SSHPublicKeys: types.ListNull(types.StringType),
			Password:      types.StringValue("abcdefghijklmnopqrstuvwx"),
		},
	}
}

func planLeaseForTest(t *testing.T, config byokLeaseModel, private privateState, creating bool, c *client.Client) (byokLeaseModel, diag.Diagnostics) {
	t.Helper()
	r := &byokLeaseResource{client: c}
	plan := byokLeaseModel{
		SSHKeys: types.ListNull(types.StringType),
		Labels:  types.MapNull(types.StringType),
	}
	var diags diag.Diagnostics
	r.planLease(context.Background(), &plan, config, private, creating, &diags)
	return plan, diags
}

// TestLeaseCreationTokenIsGeneratedOnce pins decision §11 r9(a): users never
// author creation_token. The plan leaves it unknown, Create generates exactly
// one token and persists it in private state, and every later plan reuses it.
func TestLeaseCreationTokenIsGeneratedOnce(t *testing.T) {
	private := newFakePrivateState()
	config := leaseCreateConfig()

	plan, diags := planLeaseForTest(t, config, private, true, nil)
	if diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	if !plan.CreationToken.IsUnknown() {
		t.Fatalf("creating plan token = %q; want unknown so Create generates it once", plan.CreationToken)
	}
	token := creationTokenForCreate(context.Background(), plan.CreationToken, private, &diags)
	if diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	if !byokCreationTokenPattern.MatchString(token.ValueString()) {
		t.Fatalf("generated token %q does not match the schema pattern", token.ValueString())
	}
	if stored := private.token(t); stored != token.ValueString() {
		t.Fatalf("private token %q != returned token %q", stored, token.ValueString())
	}

	// A replan of the existing resource reuses the stored token.
	replan, diags := planLeaseForTest(t, config, private, false, nil)
	if diags.HasError() {
		t.Fatalf("replan: %v", diags)
	}
	if replan.CreationToken.ValueString() != token.ValueString() {
		t.Fatalf("replan token %q != original %q", replan.CreationToken.ValueString(), token.ValueString())
	}
}

// TestLeaseCreationTokenSurvivesImport pins that an imported resource plans no
// replacement: there is no token to recover, so the provider must not invent one.
func TestLeaseCreationTokenSurvivesImport(t *testing.T) {
	config := leaseCreateConfig()
	imported := leaseCreateConfig()
	imported.CredentialID = types.StringValue(byokRelayID)

	plan, diags := planLeaseForTest(t, config, newFakePrivateState(), false, nil)
	if diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	if !plan.CreationToken.IsNull() {
		t.Fatalf("imported plan token = %q; want null so import never replaces", plan.CreationToken.ValueString())
	}
}

// TestLeaseNativeAttributeAliases pins decision §11 r9(c): an hcloud_server /
// digitalocean_droplet block drops in with native attribute names and native
// cloud slugs accepted as-is.
func TestLeaseNativeAttributeAliases(t *testing.T) {
	config := byokLeaseModel{
		CredentialID: types.StringValue(byokRelayID),
		Name:         types.StringValue("drop-in"),
		ServerType:   types.StringValue("cpx22"),
		Image:        types.StringValue("debian-13"),
		Location:     types.StringValue("fsn1"),
		SSHKeys:      types.ListValueMust(types.StringType, []attr.Value{types.StringValue("ssh-ed25519 sample-fake-key")}),
		TTL:          types.StringValue("3h"),
		MaxUSD:       types.StringValue("0.120"),
	}
	plan, diags := planLeaseForTest(t, config, newFakePrivateState(), true, nil)
	if diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	if got := plan.Hostname.ValueString(); got != "drop-in" {
		t.Errorf("name did not fill hostname: %q", got)
	}
	if got := plan.PlanID.ValueString(); got != "cpx22" {
		t.Errorf("server_type did not fill plan_id: %q", got)
	}
	if got := plan.ImageID.ValueString(); got != "debian-13" {
		t.Errorf("image did not fill image_id: %q", got)
	}
	if got := plan.Region.ValueString(); got != "fsn1" {
		t.Errorf("location did not fill region: %q", got)
	}
	if got := plan.TTLSeconds.ValueInt64(); got != 10800 {
		t.Errorf("ttl did not fill ttl_seconds: %d", got)
	}
	if !plan.SSHPublicKeys.Equal(config.SSHKeys) {
		t.Errorf("ssh_keys did not fill ssh_public_keys")
	}
}

func TestLeaseAliasConflictsAreRejected(t *testing.T) {
	cases := map[string]func(*byokLeaseModel){
		"server_type and size": func(c *byokLeaseModel) {
			c.ServerType, c.Size = types.StringValue("cpx22"), types.StringValue("cpx21")
		},
		"plan_id and plan disagree": func(c *byokLeaseModel) {
			c.PlanID, c.Plan = types.StringValue("cx22"), types.StringValue("cpx22")
		},
		"image and image_id disagree": func(c *byokLeaseModel) {
			c.ImageID, c.Image = types.StringValue("debian-13"), types.StringValue("ubuntu-24.04")
		},
		"ttl and ttl_seconds disagree": func(c *byokLeaseModel) {
			c.TTL = types.StringValue("1h")
		},
		"ssh_keys and ssh_public_keys": func(c *byokLeaseModel) {
			c.SSHKeys = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("ssh-ed25519 sample-fake-key")})
			c.SSHPublicKeys = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("ssh-ed25519 second-fake-key")})
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			config := leaseCreateConfig()
			mutate(&config)
			_, diags := planLeaseForTest(t, config, newFakePrivateState(), true, nil)
			if !diags.HasError() {
				t.Fatal("conflicting aliases were accepted")
			}
			text := diags.Errors()[0].Summary() + diags.Errors()[0].Detail()
			if !strings.Contains(text, "Conflict") && !strings.Contains(text, "conflict") && !strings.Contains(text, "both") && !strings.Contains(text, "Invalid lease lifetime") {
				t.Fatalf("unhelpful conflict diagnostic: %s", text)
			}
		})
	}
}

func TestLeaseTTLParsesDurations(t *testing.T) {
	for value, want := range map[string]int64{"3h": 10800, "90m": 5400, "1h30m": 5400, "300s": 300, "168h": 604800, "720h": 2592000} {
		got, err := parseLeaseTTL(value)
		if err != nil || got != want {
			t.Errorf("parseLeaseTTL(%q) = %d, %v; want %d", value, got, err, want)
		}
	}
	for _, value := range []string{"", "3x", "-1h", "1m", "721h", "90.5s"} {
		if _, err := parseLeaseTTL(value); err == nil {
			t.Errorf("parseLeaseTTL(%q) was accepted", value)
		}
	}
}

func TestLeaseTTLMatchesTTLSeconds(t *testing.T) {
	config := leaseCreateConfig()
	config.TTL = types.StringValue("15m") // 900 seconds
	plan, diags := planLeaseForTest(t, config, newFakePrivateState(), true, nil)
	if diags.HasError() {
		t.Fatalf("equal ttl and ttl_seconds were rejected: %v", diags)
	}
	if plan.TTLSeconds.ValueInt64() != 900 {
		t.Fatalf("ttl_seconds = %d", plan.TTLSeconds.ValueInt64())
	}
}

// credentialList serves GET /v1/byok/credentials as ByokCredentialListResponse
// (api/openapi.yaml: data plus a nullable nextCursor).
func credentialList(connections ...client.ByokCredential) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/byok/credentials" {
			http.NotFound(w, r)
			return
		}
		if connections == nil {
			connections = []client.ByokCredential{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": connections, "nextCursor": nil})
	}
}

func hetzner(id, label string) client.ByokCredential {
	return client.ByokCredential{ID: id, ProviderKey: "hetzner", Label: label, Kind: "customer_relay", Status: "validated"}
}

const (
	uxCredentialA = "aaaaaaaa-2222-2222-2222-222222222222"
	uxCredentialB = "bbbbbbbb-2222-2222-2222-222222222222"
)

// TestCloudSelectorResolvesOneConnection pins decision §11 r9(b): cloud selects
// the only validated connection for that provider.
func TestCloudSelectorResolvesOneConnection(t *testing.T) {
	c := unitClient(t, credentialList(hetzner(uxCredentialA, "prod")))
	id, err := resolveCredential(context.Background(), c, credentialSelectors{Cloud: "hetzner"})
	if err != nil || id != uxCredentialA {
		t.Fatalf("resolve = %q, %v; want %q", id, err, uxCredentialA)
	}
}

// TestCloudSelectorRejectsAmbiguity pins that an ambiguous match is a
// diagnostic, never a silent pick.
func TestCloudSelectorRejectsAmbiguity(t *testing.T) {
	c := unitClient(t, credentialList(hetzner(uxCredentialA, "prod"), hetzner(uxCredentialB, "staging")))
	_, err := resolveCredential(context.Background(), c, credentialSelectors{Cloud: "hetzner"})
	if err == nil {
		t.Fatal("two matching connections resolved silently")
	}
	var match *credentialMatchError
	if !errors.As(err, &match) || !match.ambiguous {
		t.Fatalf("want an ambiguous match error, got %v", err)
	}
	for _, want := range []string{uxCredentialA, uxCredentialB, "never picks"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("ambiguity diagnostic is missing %q: %v", want, err)
		}
	}
}

// TestPoolSelectorNarrowsCloud pins pool as a connection-label selector,
// optionally narrowed by cloud.
func TestPoolSelectorNarrowsCloud(t *testing.T) {
	digitalocean := client.ByokCredential{ID: uxCredentialA, ProviderKey: "digitalocean", Label: "staging", Status: "validated"}
	c := unitClient(t, credentialList(digitalocean, hetzner(uxCredentialB, "staging")))
	id, err := resolveCredential(context.Background(), c, credentialSelectors{Cloud: "hetzner", Pool: "staging"})
	if err != nil || id != uxCredentialB {
		t.Fatalf("resolve = %q, %v; want %q", id, err, uxCredentialB)
	}
	// pool alone matches both remaining providers and must stay ambiguous.
	if _, err := resolveCredential(context.Background(), c, credentialSelectors{Pool: "staging"}); err == nil {
		t.Fatal("pool matched two providers silently")
	}
}

func TestPinnedCredentialMustMatchSelectors(t *testing.T) {
	c := unitClient(t, credentialList(hetzner(uxCredentialA, "prod")))
	_, err := resolveCredential(context.Background(), c, credentialSelectors{CredentialID: uxCredentialA, Cloud: "digitalocean"})
	if err == nil || !strings.Contains(err.Error(), "cloud") {
		t.Fatalf("a mismatched cloud was accepted: %v", err)
	}
	_, err = resolveCredential(context.Background(), c, credentialSelectors{CredentialID: uxCredentialA, Pool: "staging"})
	if err == nil || !strings.Contains(err.Error(), "pool") {
		t.Fatalf("a mismatched pool was accepted: %v", err)
	}
}

func TestPlanDefersAnUncreatedConnectionToApply(t *testing.T) {
	c := unitClient(t, credentialList())
	var diags diag.Diagnostics
	plan, ok := planCredentialID(context.Background(), c, types.StringUnknown(), true,
		credentialSelectors{Cloud: "hetzner"}, false, true, true, &diags)
	if !ok || diags.HasError() {
		t.Fatalf("plan failed instead of deferring: %v", diags)
	}
	if !plan.IsUnknown() {
		t.Fatalf("credential_id = %q; want unknown until apply", plan.ValueString())
	}
	warned := false
	for _, d := range diags {
		if d.Severity() == diag.SeverityWarning {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("deferring produced no warning: %v", diags)
	}
}

func TestPlanRejectsAmbiguousConnection(t *testing.T) {
	c := unitClient(t, credentialList(hetzner(uxCredentialA, "prod"), hetzner(uxCredentialB, "staging")))
	var diags diag.Diagnostics
	_, ok := planCredentialID(context.Background(), c, types.StringNull(), false,
		credentialSelectors{Cloud: "hetzner"}, false, true, true, &diags)
	if ok || !diags.HasError() {
		t.Fatalf("ambiguous plan continued: %v", diags)
	}
}

// TestServerReadKeepsStateOnTransportError pins that only a typed 404 removes a
// managed server: a transport failure must keep state.
func TestServerReadKeepsStateOnTransportError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	origin := server.URL
	server.Close()
	c, err := client.New(origin, "unit-key", "unit-secret")
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	r := &serverResource{client: c}
	sch := schemaFor(t, r)
	state := stateFor(t, sch, serverModel{
		ID: types.StringValue("server-1"), SSHKeyIDs: types.SetNull(types.StringType),
		Labels: types.MapNull(types.StringType),
	})
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a transport error on read was reported as success")
	}
	if resp.State.Raw.IsNull() {
		t.Fatal("a transport error removed the resource from state")
	}
}

func TestIdempotencyPayloadMismatchClassification(t *testing.T) {
	mismatch := &client.APIError{Status: http.StatusConflict, Code: "conflict",
		Detail: "Idempotency key is already used with a different request payload"}
	if !idempotencyPayloadMismatch(mismatch) {
		t.Fatal("the control-plane payload-mismatch 409 was not recognised")
	}
	for _, err := range []error{
		&client.APIError{Status: http.StatusConflict, Code: "conflict", Detail: "BYOC server is not idle and active"},
		&client.APIError{Status: http.StatusConflict, Code: "request_in_progress"},
		&client.APIError{Code: "transport_error", Detail: "timeout"},
		&client.APIError{Status: http.StatusBadRequest, Code: "bad_request", Detail: "different request payload"},
	} {
		if idempotencyPayloadMismatch(err) {
			t.Errorf("%v was classified as an idempotency payload mismatch", err)
		}
	}
}

// TestCreationConflictDetailPinsBothOutcomes pins the 409 diagnostic: a pinned
// token must tell the user to set a new one, an auto-minted token is cleared so
// the next apply cannot replay the refused key.
func TestCreationConflictDetailPinsBothOutcomes(t *testing.T) {
	err := &client.APIError{Status: http.StatusConflict, Code: "conflict",
		Detail: "Idempotency key is already used with a different request payload"}

	auto := newFakePrivateState()
	_ = auto.SetKey(t.Context(), creationTokenPrivateKey, []byte(`"auto-token"`))
	var diags diag.Diagnostics
	detail := creationConflictDetail(t.Context(), err, false, auto, &diags)
	if !strings.Contains(detail, "cleared") || !strings.Contains(detail, "fresh one") {
		t.Fatalf("auto-token diagnostic is unclear: %q", detail)
	}
	if _, ok := auto.values[creationTokenPrivateKey]; ok {
		t.Fatal("the refused auto-minted token was not cleared")
	}

	pinned := newFakePrivateState()
	_ = pinned.SetKey(t.Context(), creationTokenPrivateKey, []byte(`"pinned-token"`))
	detail = creationConflictDetail(t.Context(), err, true, pinned, &diags)
	if !strings.Contains(detail, "set a fresh creation_token") {
		t.Fatalf("pinned-token diagnostic is unclear: %q", detail)
	}
	if _, ok := pinned.values[creationTokenPrivateKey]; !ok {
		t.Fatal("a pinned token was cleared from private state")
	}
}

// TestLeaseCreateExplainsIdempotencyMismatch pins that the Create diagnostic
// carries the API's reason and the recovery step instead of a bare 409.
func TestLeaseCreateExplainsIdempotencyMismatch(t *testing.T) {
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/public/catalog/providers":
			w.Header().Set("Date", "Mon, 14 Dec 2026 12:00:00 GMT")
			fmt.Fprint(w, `{"data":[]}`)
		case "POST /v1/byok/leases":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"errors":[{"code":"conflict","detail":"Idempotency key is already used with a different request payload"}]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	r := &byokLeaseResource{client: c}
	sch := schemaFor(t, r)
	model := byokLeaseModel{
		CreationToken: types.StringValue("6424e436-5c0d-4c65-840f-40388e78c572"),
		CredentialID:  types.StringValue(byokRelayID), PlanID: types.StringValue("cx22"),
		Region: types.StringValue("fsn1"), ImageID: types.StringValue("ubuntu-24.04"),
		TTLSeconds: types.Int64Value(900), MaxUSD: types.StringValue("1.00"),
		Hostname: types.StringValue("lease"), SSHKeys: types.ListNull(types.StringType),
		Labels:          types.MapNull(types.StringType),
		byokAccessModel: byokAccessModel{SSHPublicKeys: types.ListNull(types.StringType), Password: types.StringValue("abcdefghijklmnopqrstuvwx")},
	}
	resp := resource.CreateResponse{State: stateFor(t, sch, model)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a payload-mismatch 409 was reported as success")
	}
	detail := resp.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(detail, "different request payload") || !strings.Contains(detail, "next apply names a fresh one") {
		t.Fatalf("unhelpful 409 diagnostic: %q", detail)
	}
}

// TestLeaseCreationTokenUnknownOnCreatePlan pins the replacement path. Terraform
// gives the create half of a replacement a null prior state, and it carries the
// private state only while planning, so a create-shaped plan must leave the token
// unknown even when one is stored. A concrete token there differs between the
// plan and the apply-time plan expansion, and Terraform rejects the replacement
// with "Provider produced inconsistent final plan".
func TestLeaseCreationTokenUnknownOnCreatePlan(t *testing.T) {
	private := newFakePrivateState()
	config := leaseCreateConfig()
	_, diags := planLeaseForTest(t, config, private, true, nil)
	if diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	token := creationTokenForCreate(context.Background(), types.StringUnknown(), private, &diags)
	if diags.HasError() {
		t.Fatalf("create: %v", diags)
	}

	// A later create-shaped plan for the same resource is the create half of a
	// replacement: it must still not promise the stored token.
	replacement, diags := planLeaseForTest(t, config, private, true, nil)
	if diags.HasError() {
		t.Fatalf("replacement plan: %v", diags)
	}
	if !replacement.CreationToken.IsUnknown() {
		t.Fatalf("create-shaped plan token = %q; want unknown so the apply-time plan expansion agrees",
			replacement.CreationToken.ValueString())
	}
	// Create still reuses the stored token, so a retried create stays idempotent.
	if reused := creationTokenForCreate(context.Background(), replacement.CreationToken, private, &diags); reused.ValueString() != token.ValueString() {
		t.Fatalf("create reused token %q; want the stored %q", reused.ValueString(), token.ValueString())
	}
}
