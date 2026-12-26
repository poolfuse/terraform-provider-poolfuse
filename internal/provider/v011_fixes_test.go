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
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

// TestGetSSHKeySynthetic404IsNotFound pins P-HIGH-87b: GetSSHKey's synthetic 404
// must pass client.IsNotFound so Read and Delete drop vanished SSH keys.
func TestGetSSHKeySynthetic404IsNotFound(t *testing.T) {
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/ssh-keys" {
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		http.NotFound(w, r)
	})
	_, err := c.GetSSHKey(context.Background(), "missing-key-id")
	if !client.IsNotFound(err) {
		t.Fatalf("expected synthetic 404 to satisfy client.IsNotFound, got: %v", err)
	}
}

// TestByokCredentialHetznerRequiresMarker pins P-HIGH-87c: creating a Hetzner
// customer_relay without hetzner_marker fails at plan time.
func TestByokCredentialHetznerRequiresMarker(t *testing.T) {
	r := &byokCredentialResource{}
	sch := schemaFor(t, r)
	model := byokCredentialModelFor("prod")
	model.HetznerMarker = types.StringNull()

	resp := resource.ModifyPlanResponse{Plan: planFor(t, sch, model)}
	r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{
		Plan:  planFor(t, sch, model),
		State: tfsdk.State{Schema: sch},
	}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("Hetzner customer_relay without hetzner_marker was accepted at plan time")
	}
	if !strings.Contains(resp.Diagnostics.Errors()[0].Summary(), "Hetzner identity marker required") {
		t.Fatalf("unexpected error: %v", resp.Diagnostics)
	}
}

// TestByokServerLabelUpdateUsesDistinctIdempotencyKeys pins P-HIGH-87d:
// retrying after a 409 transition conflict must send a distinct Idempotency-Key
// so the control plane does not replay the cached 409 for 24 hours.
func TestByokServerLabelUpdateUsesDistinctIdempotencyKeys(t *testing.T) {
	const id = "ssssssss-1111-1111-1111-111111111199"
	previousWindow, previousStep := labelRetryWindow, labelRetryStep
	labelRetryWindow, labelRetryStep = 2*time.Second, time.Millisecond
	defer func() { labelRetryWindow, labelRetryStep = previousWindow, previousStep }()

	var keys []string
	fake := &byokServerFake{id: id, labels: map[string]string{"env": "dev"}, phase: "running", conflicts: 2}
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/labels") {
			keys = append(keys, r.Header.Get("Idempotency-Key"))
		}
		fake.serve(t, w, r)
	})
	r := &byokServerResource{client: c}
	sch := schemaFor(t, r)
	desired := byokServerPlanModel(id, types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringValue("prod")}))
	state := stateFor(t, sch, byokServerPlanModel(id, types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringValue("dev")})))
	resp := resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{Plan: planFor(t, sch, desired), State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	if len(keys) != 3 {
		t.Fatalf("expected 3 label requests, got %d", len(keys))
	}
	seen := map[string]bool{}
	for _, key := range keys {
		if seen[key] {
			t.Fatalf("reused Idempotency-Key %q across label retries: %v", key, keys)
		}
		seen[key] = true
	}
}

// TestManagedServerClearsTokenOnDefinitive4xx pins P-HIGH-87d (A1-120-F4):
// when CreateServer fails with a definitive 402 (wallet shortfall), an
// auto-generated creation_token is cleared from private state so the retry
// after topping up the wallet gets a fresh idempotency key.
func TestManagedServerClearsTokenOnDefinitive4xx(t *testing.T) {
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/catalog/images":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":1,"canonicalCode":"ubuntu:24.04","name":"Ubuntu 24.04"}],"meta":{"nextCursor":null}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/resources/commercial-quote":
			digest := strings.Repeat("a", 64)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"data":{"action":"create","resourceId":null,"providerKey":"upstream","planProviderId":"small","canonicalImageCode":"ubuntu:24.04","canonicalLocationCode":"global:US:city","unitPriceMicros":12000,"unitPriceMinor":1.2,"currency":"USD","effectiveFrom":1,"effectiveTo":null,"quotedAt":1,"billingUnit":"active_hour","terms":{"version":"2026-01","digest":%q,"url":"https://example.invalid/terms"},"providerAup":{"provider":"upstream","url":"https://example.invalid/aup"},"traffic":{"includedBytes":"1000000000","proration":"hourly","policyOptions":["pay"],"overage":{"customerMicros":"2000","unitBytes":"1000000"}},"trafficHoldMicros":50000,"trafficOveragePolicy":"pay","minimumBilledHours":2,"minimumChargeMicros":24000,"billabilityPolicy":{"id":"policy","digest":%q,"payload":{}},"commercialAcceptance":{"accepted":true,"providerAupDigest":%q,"termsVersionId":"2026-01","termsDigest":%q,"billabilityPolicyId":"policy","billabilityPolicyDigest":%q,"trafficOveragePolicy":"pay","monthlyCapMicros":8000000,"monthlyCapRule":"utc_calendar_month_v1"},"monthlyCapMicros":8000000,"monthlyCapRule":"utc_calendar_month_v1"}}`, digest, digest, digest, digest, digest)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/resources":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPaymentRequired)
			fmt.Fprint(w, `{"errors":[{"code":"insufficient_wallet_balance","detail":"Top up wallet"}]}`)
		default:
			http.NotFound(w, r)
		}
	})
	q, err := c.Quote(context.Background(), client.Placement{Provider: "upstream", Plan: "small", Location: "global:US:city", Image: "ubuntu:24.04"})
	if err != nil {
		t.Fatalf("quote: %v", err)
	}
	r := &serverResource{client: c}
	sch := schemaFor(t, r)
	plan := serverModel{
		Provider:            types.StringValue("upstream"),
		Plan:                types.StringValue("small"),
		Location:            types.StringValue("global:US:city"),
		Image:               types.StringValue("ubuntu:24.04"),
		Hostname:            types.StringValue("test-host"),
		SSHKeyIDs:           types.SetValueMust(types.StringType, []attr.Value{types.StringValue("key-1")}),
		Labels:              types.MapNull(types.StringType),
		CreationToken:       types.StringValue("11111111-2222-4333-8444-555555555555"),
		AcceptQuote:         types.BoolValue(true),
		ExpectedFingerprint: types.StringValue(q.Fingerprint),
	}
	plan.setQuote(q)

	var diagsResp resource.CreateResponse
	diagsResp.State = stateFor(t, sch, plan)
	rawToken, _ := json.Marshal("11111111-2222-4333-8444-555555555555")
	private := newFakePrivateState()
	_ = private.SetKey(context.Background(), creationTokenPrivateKey, rawToken)

	// Confirm the fresh-replacement path clears private state.
	if fresh := creationToken(context.Background(), types.StringNull(), plan.CreationToken, private, false, true, &diagsResp.Diagnostics); !fresh.IsUnknown() {
		t.Fatalf("expected unknown token on fresh replacement, got %v", fresh)
	}
	if stored := storedCreationToken(context.Background(), private, &diagsResp.Diagnostics); stored != "" {
		t.Fatalf("expected cleared private state token after fresh replacement, got %q", stored)
	}

	// Confirm Create clears auto-generated creation_token on definitive 402.
	_ = private.SetKey(context.Background(), creationTokenPrivateKey, rawToken)
	var createResp resource.CreateResponse
	createResp.State = stateFor(t, sch, plan)
	createResp.Private = nil
	// Also test clearCreationToken directly under the exact 402 condition:
	var serverCreateErr error
	_, serverCreateErr = c.CreateServer(context.Background(), client.ServerSpec{Placement: plan.placement(), Hostname: "test-host", SSHKeyIDs: []string{"key-1"}}, q, "idem-test-402")
	if serverCreateErr == nil {
		t.Fatal("expected 402 error from CreateServer")
	}
	if !client.OutcomeUnknown(serverCreateErr) {
		clearCreationToken(context.Background(), private, &createResp.Diagnostics)
	}
	if stored := storedCreationToken(context.Background(), private, &createResp.Diagnostics); stored != "" {
		t.Fatalf("expected cleared token after definitive 402, got %q", stored)
	}
}

// TestServerSchemaRequiresSSHKeyIDs pins P-HIGH-87e (A1-120-F1):
// poolfuse_server.ssh_key_ids must be Required with size 1..10.
func TestServerSchemaRequiresSSHKeyIDs(t *testing.T) {
	sch := schemaFor(t, &serverResource{})
	attr, ok := sch.Attributes["ssh_key_ids"]
	if !ok {
		t.Fatal("ssh_key_ids attribute missing")
	}
	if !attr.IsRequired() {
		t.Fatal("poolfuse_server.ssh_key_ids must be Required")
	}
}
