package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

// TestByokLeaseReadExposesSlugs pins TF-10/M12: the API always returns the
// resolved plan/image slugs, and a refresh that drops them must fail here.
func TestByokLeaseReadExposesSlugs(t *testing.T) {
	const id = "l000000000000000000000000000000a"
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, "running", nil, false))
	})
	r := &byokLeaseResource{client: c}
	sch := schemaFor(t, r)
	state := stateFor(t, sch, leaseStateModel(id, "running"))
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	var got byokLeaseModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.PlanSlug.ValueString() != "cx22" || got.ImageSlug.ValueString() != "ubuntu-24.04" {
		t.Fatalf("plan_slug=%q image_slug=%q", got.PlanSlug.ValueString(), got.ImageSlug.ValueString())
	}
	if got.PlanID.ValueString() != "cx22" || got.ImageID.ValueString() != "42" {
		t.Fatalf("native ids were not filled: plan=%q image=%q", got.PlanID.ValueString(), got.ImageID.ValueString())
	}
}

// byokServerFake serves one BYOK server with the given labels, plus an in-place
// label route that counts calls.
type byokServerFake struct {
	id         string
	labels     map[string]string
	phase      string
	labelCalls int
	conflicts  int // label POSTs answered with the applying 409 before succeeding
	lastBody   map[string]string
}

func (f *byokServerFake) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/byok/servers/"+f.id:
		fmt.Fprintf(w, `{"data":{"id":%q,"credentialId":"cred","hostname":"host","region":"fsn1","planId":"cx22","imageId":"ubuntu-24.04","phase":%q,"action":"","operationId":"op","createdAt":%d,"labels":%s,"instance":null}}`,
			f.id, f.phase, int64(1700000000000), labelJSON(f.labels))
	case r.Method == http.MethodPost && r.URL.Path == "/v1/byok/servers/"+f.id+"/labels":
		f.labelCalls++
		if f.conflicts > 0 {
			f.conflicts--
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"errors":[{"code":"conflict","detail":"BYOC server is not idle and active"}]}`)
			return
		}
		var body struct {
			Labels map[string]string `json:"labels"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("label body: %v", err)
		}
		f.labels = body.Labels
		fmt.Fprintf(w, `{"data":{"id":%q,"credentialId":"cred","hostname":"host","region":"fsn1","planId":"cx22","imageId":"ubuntu-24.04","phase":%q,"action":"","operationId":"op","createdAt":%d,"labels":%s,"instance":null}}`,
			f.id, f.phase, int64(1700000000000), labelJSON(f.labels))
	default:
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}
}

func labelJSON(labels map[string]string) string {
	if labels == nil {
		return "null"
	}
	raw, _ := json.Marshal(labels)
	return string(raw)
}

func byokServerPlanModel(id string, labels types.Map) byokServerModel {
	return byokServerModel{
		ID: types.StringValue(id), CredentialID: types.StringValue("cred"),
		Hostname: types.StringValue("host"), Region: types.StringValue("fsn1"),
		PlanID: types.StringValue("cx22"), ImageID: types.StringValue("ubuntu-24.04"),
		DesiredPower:    types.StringValue("running"),
		VolumeIDs:       types.ListNull(types.StringType),
		byokAccessModel: byokAccessModel{SSHPublicKeys: types.ListNull(types.StringType), Password: types.StringNull()},
		Labels:          labels,
	}
}

// TestByokServerEmptyLabelsConverge pins TF-5: labels = {} against a server with
// no labels must leave an empty map in state so the next plan is empty.
func TestByokServerEmptyLabelsConverge(t *testing.T) {
	const id = "ssssssss-1111-1111-1111-111111111112"
	fake := &byokServerFake{id: id, labels: nil, phase: "running"}
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) { fake.serve(t, w, r) })
	r := &byokServerResource{client: c}
	sch := schemaFor(t, r)
	empty := types.MapValueMust(types.StringType, map[string]attr.Value{})
	state := stateFor(t, sch, byokServerPlanModel(id, types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringValue("dev")})))
	planModel := byokServerPlanModel(id, empty)
	resp := resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{Plan: planFor(t, sch, planModel), State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	if fake.labelCalls != 0 {
		t.Fatalf("an empty desired map equal to no labels still called the API (%d)", fake.labelCalls)
	}
	var got byokServerModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.Labels.IsNull() {
		t.Fatal("labels = {} converged to null, which re-plans the same diff forever")
	}
	if len(got.Labels.Elements()) != 0 {
		t.Fatalf("labels = %v", got.Labels.Elements())
	}
}

// TestByokServerLabelUpdateRetriesWhileApplying pins TF-6: a 409 while the
// server applies a transition is retried inside the bounded window.
func TestByokServerLabelUpdateRetriesWhileApplying(t *testing.T) {
	const id = "ssssssss-1111-1111-1111-111111111113"
	previousWindow, previousStep := labelRetryWindow, labelRetryStep
	labelRetryWindow, labelRetryStep = 2*time.Second, time.Millisecond
	defer func() { labelRetryWindow, labelRetryStep = previousWindow, previousStep }()

	fake := &byokServerFake{id: id, labels: map[string]string{"env": "dev"}, phase: "running", conflicts: 2}
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) { fake.serve(t, w, r) })
	r := &byokServerResource{client: c}
	sch := schemaFor(t, r)
	desired := byokServerPlanModel(id, types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringValue("prod")}))
	state := stateFor(t, sch, byokServerPlanModel(id, types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringValue("dev")})))
	resp := resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{Plan: planFor(t, sch, desired), State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	if fake.labelCalls != 3 {
		t.Fatalf("label calls = %d, want 3 (two refusals then success)", fake.labelCalls)
	}
	if fake.labels["env"] != "prod" {
		t.Fatalf("labels = %v", fake.labels)
	}
}

// TestByokServerLabelUpdateGivesActionableMessage pins the other half of TF-6.
func TestByokServerLabelUpdateGivesActionableMessage(t *testing.T) {
	const id = "ssssssss-1111-1111-1111-111111111114"
	previousWindow, previousStep := labelRetryWindow, labelRetryStep
	labelRetryWindow, labelRetryStep = 20*time.Millisecond, time.Millisecond
	defer func() { labelRetryWindow, labelRetryStep = previousWindow, previousStep }()

	fake := &byokServerFake{id: id, labels: map[string]string{"env": "dev"}, phase: "applying", conflicts: 1000}
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) { fake.serve(t, w, r) })
	r := &byokServerResource{client: c}
	sch := schemaFor(t, r)
	desired := byokServerPlanModel(id, types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringValue("prod")}))
	state := stateFor(t, sch, byokServerPlanModel(id, types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringValue("dev")})))
	resp := resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{Plan: planFor(t, sch, desired), State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("update succeeded while the server never became idle")
	}
	if !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "still applying a transition") {
		t.Fatalf("message=%q", resp.Diagnostics.Errors()[0].Detail())
	}
}

// TestSSHKeyAdoptionTakesRegisteredName pins TF-7's success half: the same name
// is adopted with a warning and the state records the API row.
func TestSSHKeyAdoptionTakesRegisteredName(t *testing.T) {
	const material = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKeyMaterialHere user@example"
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, `{"data":[{"id":"key-existing","name":"build","publicKey":%q,"fingerprint":"SHA256:abc"}]}`, material)
			return
		}
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"errors":[{"code":"conflict","detail":"SSH key already exists"}]}`)
	})
	r := &sshKeyResource{client: c}
	sch := schemaFor(t, r)
	model := sshKeyModel{ID: types.StringNull(), Name: types.StringValue("build"),
		PublicKey: types.StringValue(material), Fingerprint: types.StringNull(), Adopted: types.BoolNull()}
	resp := resource.CreateResponse{State: stateFor(t, sch, model)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	var got sshKeyModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.ID.ValueString() != "key-existing" || !got.Adopted.ValueBool() || got.Name.ValueString() != "build" {
		t.Fatalf("state=%+v", got)
	}
	warned := false
	for _, d := range resp.Diagnostics {
		if d.Severity() == diag.SeverityWarning && strings.Contains(d.Summary(), "Adopted") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("adoption produced no warning: %v", resp.Diagnostics)
	}
}

// TestSSHKeyAdoptionRefusesAnotherName pins TF-7's safe half: a key registered
// under another name is never silently tracked (which would plan a replacement
// and delete a key this configuration does not own).
func TestSSHKeyAdoptionRefusesAnotherName(t *testing.T) {
	const material = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKeyMaterialHere user@example"
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, `{"data":[{"id":"key-other","name":"owned-by-someone-else","publicKey":%q,"fingerprint":"SHA256:abc"}]}`, material)
			return
		}
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"errors":[{"code":"conflict","detail":"SSH key already exists"}]}`)
	})
	r := &sshKeyResource{client: c}
	sch := schemaFor(t, r)
	model := sshKeyModel{ID: types.StringNull(), Name: types.StringValue("mine"),
		PublicKey: types.StringValue(material), Fingerprint: types.StringNull(), Adopted: types.BoolNull()}
	resp := resource.CreateResponse{State: stateFor(t, sch, model)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("create silently adopted a key registered under another name")
	}
	detail := resp.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(detail, "owned-by-someone-else") || !strings.Contains(detail, "Nothing was created or destroyed") {
		t.Fatalf("message=%q", detail)
	}
	var got sshKeyModel
	if diags := resp.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if got.ID.ValueString() != "" {
		t.Fatalf("state was written: %+v", got)
	}
}

// TestSSHKeyModifyPlanKeepsAdoptedName pins the second half of TF-7: a rename of
// an adopted key must not plan a replacement.
func TestSSHKeyModifyPlanKeepsAdoptedName(t *testing.T) {
	const material = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKeyMaterialHere user@example"
	r := &sshKeyResource{}
	sch := schemaFor(t, r)
	state := stateFor(t, sch, sshKeyModel{ID: types.StringValue("key-existing"), Name: types.StringValue("registered"),
		PublicKey: types.StringValue(material), Fingerprint: types.StringValue("SHA256:abc"), Adopted: types.BoolValue(true)})
	planModel := sshKeyModel{ID: types.StringValue("key-existing"), Name: types.StringValue("renamed"),
		PublicKey: types.StringValue(material), Fingerprint: types.StringValue("SHA256:abc"), Adopted: types.BoolValue(true)}
	resp := resource.ModifyPlanResponse{Plan: planFor(t, sch, planModel)}
	r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{Plan: planFor(t, sch, planModel), State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("modify plan: %v", resp.Diagnostics)
	}
	var got sshKeyModel
	if diags := resp.Plan.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	if got.Name.ValueString() != "registered" {
		t.Fatalf("planned name=%q, want the registered name", got.Name.ValueString())
	}
	warned := false
	for _, d := range resp.Diagnostics {
		if d.Severity() == diag.SeverityWarning {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("no warning for the ignored rename: %v", resp.Diagnostics)
	}
}

// byokCredentialModelFor builds a customer_relay credential plan.
func byokCredentialModelFor(label string) byokCredentialModel {
	return byokCredentialModel{
		ID: types.StringNull(), CreationToken: types.StringNull(),
		ProviderKey: types.StringValue("hetzner"), Label: types.StringValue(label),
		Kind: types.StringValue("customer_relay"), RelayURL: types.StringValue("https://relay.test.workers.dev"),
		RelayKeyID: types.StringValue(strings.Repeat("a", 64)), HetznerMarker: types.StringValue("11111111-2222-4333-8444-555555555555"),
		ConfigJSON: types.StringNull(), CredentialJSON: types.StringNull(), Validate: types.BoolValue(true),
		Status: types.StringNull(), ValidatedAt: types.Int64Null(), CreatedAt: types.Int64Null(),
	}
}

func credentialClient(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *client.Client {
	t.Helper()
	return unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/public/catalog/providers" {
			w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		handler(w, r)
	})
}

// TestByokCredentialCreateWithoutTokenUsesFreshKeys pins the no-token half of
// TF-12/TF-13: each create is its own key, so two configurations never share a
// row and destroy-then-create has no ceiling.
func TestByokCredentialCreateWithoutTokenUsesFreshKeys(t *testing.T) {
	var keys []string
	c := credentialClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/byok/credentials" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		fmt.Fprintf(w, `{"data":{"id":"conn-%d","providerKey":"hetzner","label":"prod","kind":"customer_relay","status":"validated","createdAt":%d}}`,
			len(keys), time.Now().UnixMilli())
	})
	r := &byokCredentialResource{client: c}
	sch := schemaFor(t, r)
	for i := 0; i < 12; i++ { // a rotation history deeper than any fixed generation space
		model := byokCredentialModelFor("prod")
		resp := resource.CreateResponse{State: stateFor(t, sch, model)}
		r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("create %d: %v", i+1, resp.Diagnostics)
		}
	}
	if len(keys) != 12 {
		t.Fatalf("posts = %d", len(keys))
	}
	seen := map[string]bool{}
	for _, key := range keys {
		if seen[key] {
			t.Fatalf("repeated idempotency key %q across creates", key)
		}
		seen[key] = true
	}
}

// TestByokCredentialCreateWithTokenReplays pins the token half: the same token
// and identity replay the same key, so a crash retry finds the committed row.
func TestByokCredentialCreateWithTokenReplays(t *testing.T) {
	// A killed apply: the first process commits and loses the response; a second
	// process (a fresh resource instance) retries with the same token.
	var keys []string
	rows := map[string]client.ByokCredential{}
	c := credentialClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			row := client.ByokCredential{ID: "conn-1", ProviderKey: "hetzner", Label: "prod",
				Kind: "customer_relay", Status: "validated", CreatedAt: int64Ptr(1_700_000_000_000)}
			rows[row.ID] = row
			fmt.Fprintf(w, `{"data":{"id":"conn-1","providerKey":"hetzner","label":"prod","kind":"customer_relay","status":"validated","createdAt":1700000000000}}`)
		case http.MethodGet:
			items := make([]client.ByokCredential, 0, len(rows))
			for _, row := range rows {
				items = append(items, row)
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"data": items, "nextCursor": nil}); err != nil {
				t.Error(err)
			}
		}
	})
	sch := schemaFor(t, &byokCredentialResource{})
	model := byokCredentialModelFor("prod")
	model.CreationToken = types.StringValue("cred-build-0001")
	for i := 0; i < 2; i++ {
		// A new provider process for the retry: the registry starts empty.
		resetTokenClaims()
		r := &byokCredentialResource{client: c}
		resp := resource.CreateResponse{State: stateFor(t, sch, model)}
		r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("create %d: %v", i+1, resp.Diagnostics)
		}
		if i == 1 {
			var warned bool
			for _, d := range resp.Diagnostics {
				if d.Severity() == diag.SeverityWarning && strings.Contains(d.Summary(), "already existed") {
					warned = true
				}
			}
			if !warned {
				t.Fatalf("a replayed, pre-existing credential produced no warning: %v", resp.Diagnostics)
			}
		}
	}
	if len(keys) != 2 || keys[0] != keys[1] {
		t.Fatalf("keys = %v, want the same key twice", keys)
	}
}

// TestByokCredentialListFailureWarns pins TF-2(b): when the pre-list fails the
// create proceeds but says adoption could not be checked.
func TestByokCredentialListFailureWarns(t *testing.T) {
	c := credentialClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"errors":[{"code":"internal_error","detail":"boom"}]}`)
			return
		}
		fmt.Fprint(w, `{"data":{"id":"conn-1","providerKey":"hetzner","label":"prod","kind":"customer_relay","status":"validated"}}`)
	})
	r := &byokCredentialResource{client: c}
	sch := schemaFor(t, r)
	model := byokCredentialModelFor("prod")
	model.CreationToken = types.StringValue("cred-build-0001")
	resp := resource.CreateResponse{State: stateFor(t, sch, model)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	var warned bool
	for _, d := range resp.Diagnostics {
		if d.Severity() == diag.SeverityWarning && strings.Contains(d.Summary(), "Could not check") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("no warning when the pre-list failed: %v", resp.Diagnostics)
	}
}

// TestByokCredentialKeyIgnoresSecrets pins TF-12's secret rule: the key must not
// depend on config_json or credential_json, directly or hashed.
func TestByokCredentialKeyIgnoresSecrets(t *testing.T) {
	r := &byokCredentialResource{client: unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
	})}
	model := byokCredentialModelFor("prod")
	model.CreationToken = types.StringValue("cred-build-0001")
	first := client.ByokCredentialSpec{ProviderKey: "hetzner", Label: "prod", Kind: "customer_relay",
		Config: json.RawMessage(`{"tenant":"a"}`), Credential: json.RawMessage(`{"token":"secret-one"}`)}
	second := client.ByokCredentialSpec{ProviderKey: "hetzner", Label: "prod", Kind: "customer_relay",
		Config: json.RawMessage(`{"tenant":"a"}`), Credential: json.RawMessage(`{"token":"secret-two"}`)}
	keyOne, keyTwo := r.createKey(model, first), r.createKey(model, second)
	if keyOne != keyTwo {
		t.Fatalf("the idempotency key depends on the secret payload: %q vs %q", keyOne, keyTwo)
	}
	if strings.Contains(strings.ToLower(keyOne), "secret") {
		t.Fatalf("the key carries secret material: %q", keyOne)
	}
}

// TestByokCredentialCreateExplainsExistingAccount pins TF-12's loud duplicate:
// the error names the other configuration or interrupted apply and quotes the
// import command with the real id.
func TestByokCredentialCreateExplainsExistingAccount(t *testing.T) {
	c := credentialClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"errors":[{"code":"provider_account_already_connected","detail":"This provider account is already connected"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/byok/credentials":
			fmt.Fprint(w, `{"data":[{"id":"conn-other","providerKey":"hetzner","label":"prod","kind":"customer_relay","status":"validated"}]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	})
	r := &byokCredentialResource{client: c}
	sch := schemaFor(t, r)
	model := byokCredentialModelFor("prod")
	resp := resource.CreateResponse{State: stateFor(t, sch, model)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a duplicate account was accepted")
	}
	detail := resp.Diagnostics.Errors()[0].Detail()
	for _, want := range []string{"another configuration", "interrupted apply", "delete the unused connection in the dashboard", "poolfuse_byok_credential.<name> <connection id>", "confirm it is the account this configuration names", "conn-other"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail %q is missing %q", detail, want)
		}
	}
}

// TestByokCredentialValidateUsesFreshKey pins TF-17: validation must not replay a
// cached 200 from the previous day.
func TestByokCredentialValidateUsesFreshKey(t *testing.T) {
	var keys []string
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		fmt.Fprint(w, `{"data":{"id":"conn-1","providerKey":"hetzner","label":"prod","kind":"custodial","status":"validated"}}`)
	})
	r := &byokCredentialResource{client: c}
	model := byokCredentialModelFor("prod")
	model.ID = types.StringValue("conn-1")
	for i := 0; i < 2; i++ {
		var diags diag.Diagnostics
		r.validate(context.Background(), &model, &diags)
		if diags.HasError() {
			t.Fatalf("validate: %v", diags)
		}
	}
	if len(keys) != 2 || keys[0] == keys[1] {
		t.Fatalf("keys = %v, want two distinct keys", keys)
	}
}

// TestByokCredentialTokenReuseExplainsRotation pins the documented way out when a
// replacement kept its token: the error must say to set a new creation_token.
func TestByokCredentialTokenReuseExplainsRotation(t *testing.T) {
	c := credentialClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"errors":[{"code":"conflict","detail":"Connection key already used"}]}`)
	})
	r := &byokCredentialResource{client: c}
	sch := schemaFor(t, r)
	model := byokCredentialModelFor("prod")
	model.CreationToken = types.StringValue("cred-build-0001")
	resp := resource.CreateResponse{State: stateFor(t, sch, model)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a reused token was accepted")
	}
	detail := resp.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(detail, "set a new creation_token") {
		t.Fatalf("detail=%q", detail)
	}
}

// TestByokCredentialImportThenReadThenPlan pins TF-1: the import the 409 text
// recommends must work, Read must recover the identity the API returns, and a
// configuration without the create-only secrets must plan no change.
func TestByokCredentialImportThenReadThenPlan(t *testing.T) {
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/byok/credentials" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		// metadata() from src/modules/byok/routes.ts: id, providerKey, label,
		// kind (relay only), status, validatedAt, createdAt.
		fmt.Fprint(w, `{"data":[{"id":"conn-1","providerKey":"hetzner","label":"prod","kind":"customer_relay","status":"validated"}],"nextCursor":null}`)
	})
	r := &byokCredentialResource{client: c}
	sch := schemaFor(t, r)

	importResp := resource.ImportStateResponse{State: nullState(t, sch)}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "conn-1"}, &importResp)
	if importResp.Diagnostics.HasError() {
		t.Fatalf("import: %v", importResp.Diagnostics)
	}
	var imported byokCredentialModel
	if diags := importResp.State.Get(context.Background(), &imported); diags.HasError() {
		t.Fatalf("imported state: %v", diags)
	}
	if imported.ID.ValueString() != "conn-1" {
		t.Fatalf("imported id=%q", imported.ID.ValueString())
	}

	readResp := resource.ReadResponse{State: importResp.State}
	r.Read(context.Background(), resource.ReadRequest{State: importResp.State}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}
	var state byokCredentialModel
	if diags := readResp.State.Get(context.Background(), &state); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if state.ProviderKey.ValueString() != "hetzner" || state.Label.ValueString() != "prod" ||
		state.Kind.ValueString() != "customer_relay" {
		t.Fatalf("read did not recover the identity: %+v", state)
	}
	// The secret and relay fields are never returned; they must stay null.
	for name, value := range map[string]types.String{
		"relay_url": state.RelayURL, "relay_key_id": state.RelayKeyID,
		"config_json": state.ConfigJSON, "credential_json": state.CredentialJSON,
		"creation_token": state.CreationToken,
	} {
		if !value.IsNull() {
			t.Fatalf("%s was invented on import: %q", name, value.ValueString())
		}
	}

	// The configuration of an imported relay connection, per the docs: identity
	// only. Every replace-only attribute must match state, so the plan is empty.
	config := byokCredentialModel{
		ID: types.StringNull(), CreationToken: types.StringNull(),
		ProviderKey: types.StringValue("hetzner"), Label: types.StringValue("prod"),
		Kind: types.StringValue("customer_relay"), RelayURL: types.StringNull(),
		RelayKeyID: types.StringNull(), HetznerMarker: types.StringNull(),
		ConfigJSON: types.StringNull(), CredentialJSON: types.StringNull(),
		Validate: types.BoolValue(true), Status: types.StringNull(),
		ValidatedAt: types.Int64Null(), CreatedAt: types.Int64Null(),
	}
	replaceOnly := map[string][2]types.String{
		"provider_key":    {config.ProviderKey, state.ProviderKey},
		"label":           {config.Label, state.Label},
		"kind":            {config.Kind, state.Kind},
		"relay_url":       {config.RelayURL, state.RelayURL},
		"relay_key_id":    {config.RelayKeyID, state.RelayKeyID},
		"config_json":     {config.ConfigJSON, state.ConfigJSON},
		"credential_json": {config.CredentialJSON, state.CredentialJSON},
		"creation_token":  {config.CreationToken, state.CreationToken},
	}
	for name, pair := range replaceOnly {
		if !pair[0].Equal(pair[1]) {
			t.Fatalf("%s differs between config and imported state (%v vs %v): the plan would replace the connection", name, pair[0], pair[1])
		}
	}
}

// TestByokCredentialCreatePlanRequiresSecrets pins that the create-only secrets
// are required when planning a new connection but not for an existing one, which
// is what makes the import above usable.
func TestByokCredentialCreatePlanRequiresSecrets(t *testing.T) {
	r := &byokCredentialResource{}
	sch := schemaFor(t, r)
	relayWithoutSecrets := byokCredentialModelFor("prod")
	relayWithoutSecrets.RelayURL = types.StringNull()
	relayWithoutSecrets.RelayKeyID = types.StringNull()

	createResp := resource.ModifyPlanResponse{Plan: planFor(t, sch, relayWithoutSecrets)}
	r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{
		Plan: planFor(t, sch, relayWithoutSecrets), State: tfsdk.State{Schema: sch},
	}, &createResp)
	if !createResp.Diagnostics.HasError() {
		t.Fatal("a create plan without relay settings was accepted")
	}

	existing := stateFor(t, sch, byokCredentialModelFor("prod"))
	updateResp := resource.ModifyPlanResponse{Plan: planFor(t, sch, relayWithoutSecrets)}
	r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{
		Plan: planFor(t, sch, relayWithoutSecrets), State: existing,
	}, &updateResp)
	if updateResp.Diagnostics.HasError() {
		t.Fatalf("an existing (imported) connection was rejected for missing secrets: %v", updateResp.Diagnostics)
	}
}

// TestByokCredentialClaimReleasesOnDefinitiveFailure pins the retry rule: a
// create that provably created nothing frees its token for the next attempt in
// the same process.
func TestByokCredentialClaimReleasesOnDefinitiveFailure(t *testing.T) {
	var posts int
	c := credentialClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"data":[],"nextCursor":null}`)
			return
		}
		posts++
		if posts == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			fmt.Fprint(w, `{"errors":[{"code":"invalid_request","detail":"placement rejected"}]}`)
			return
		}
		fmt.Fprint(w, `{"data":{"id":"conn-1","providerKey":"hetzner","label":"prod","kind":"customer_relay","status":"validated"}}`)
	})
	sch := schemaFor(t, &byokCredentialResource{})
	model := byokCredentialModelFor("prod")
	model.CreationToken = types.StringValue("retry-token-0001")
	first := resource.CreateResponse{State: stateFor(t, sch, model)}
	(&byokCredentialResource{client: c}).Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &first)
	if !first.Diagnostics.HasError() {
		t.Fatal("the rejected create succeeded")
	}
	second := resource.CreateResponse{State: stateFor(t, sch, model)}
	(&byokCredentialResource{client: c}).Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &second)
	if second.Diagnostics.HasError() {
		t.Fatalf("the token stayed claimed after a definitive failure: %v", second.Diagnostics)
	}
	if posts != 2 {
		t.Fatalf("posts = %d", posts)
	}
}

// TestByokCredentialClaimSurvivesUnknownOutcome pins the other half: an unknown
// outcome may have created the connection, so the claim must stay.
func TestByokCredentialClaimSurvivesUnknownOutcome(t *testing.T) {
	c := credentialClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"data":[],"nextCursor":null}`)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, `{"errors":[{"code":"temporarily_unavailable","detail":"try again"}]}`)
	})
	sch := schemaFor(t, &byokCredentialResource{})
	model := byokCredentialModelFor("prod")
	model.CreationToken = types.StringValue("unknown-token-0001")
	first := resource.CreateResponse{State: stateFor(t, sch, model)}
	(&byokCredentialResource{client: c}).Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &first)
	if !first.Diagnostics.HasError() {
		t.Fatal("the unavailable create succeeded")
	}
	second := resource.CreateResponse{State: stateFor(t, sch, model)}
	(&byokCredentialResource{client: c}).Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &second)
	if !second.Diagnostics.HasError() || !strings.Contains(second.Diagnostics.Errors()[0].Summary(), "creation_token") {
		t.Fatalf("an unknown outcome released the claim: %v", second.Diagnostics)
	}
}

// TestCreationTokenClaimsAreScopedToOneTenant pins the registry key: the same
// token used against two API origins or key ids must not collide, so an aliased
// provider for another tenant is never refused for someone else's block.
func TestCreationTokenClaimsAreScopedToOneTenant(t *testing.T) {
	first := unitClient(t, func(w http.ResponseWriter, r *http.Request) {})
	second := unitClient(t, func(w http.ResponseWriter, r *http.Request) {})
	resetTokenClaims()
	defer resetTokenClaims()
	claimA, ok := claimCreationToken(first, "tenant-scope-token-1")
	if !ok {
		t.Fatal("first claim refused")
	}
	claimB, ok := claimCreationToken(second, "tenant-scope-token-1")
	if !ok {
		t.Fatal("a second tenant's identical token was refused")
	}
	if _, ok := claimCreationToken(first, "tenant-scope-token-1"); ok {
		t.Fatal("the same tenant claimed one token twice")
	}
	claimA.release()
	claimB.release()
	if _, ok := claimCreationToken(first, "tenant-scope-token-1"); !ok {
		t.Fatal("release did not free the claim")
	}
	resetTokenClaims()
}
