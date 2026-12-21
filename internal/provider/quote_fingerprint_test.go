package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// quoteWalletAPI serves the smallest API that can plan and create a
// poolfuse_server: the image catalog, one commercial quote and provisioning.
// Every successful provision moves the org-wide wallet projection
// (requiredBalanceMicros and trafficHoldMicros), exactly as the real API does
// once the first server holds funds.
type quoteWalletAPI struct {
	mu              sync.Mutex
	requiredBalance int64
	trafficHold     int64
	quotedAt        int64
	created         int
	quoteWallets    []int64
}

func (a *quoteWalletAPI) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/catalog/images":
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"canonicalCode":"ubuntu:24.04","type":"os","name":"Ubuntu","architecture":"amd64","providerCount":1}],"meta":{"nextCursor":null}}`)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/resources/commercial-quote":
		a.quotedAt++
		a.quoteWallets = append(a.quoteWallets, a.requiredBalance)
		writeData(w, http.StatusOK, a.quote())
	case r.Method == http.MethodPost && r.URL.Path == "/v1/resources":
		a.created++
		id := fmt.Sprintf("server-%d", a.created)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "accepted", "resourceId": id, "action": "provision", "taskId": "provision:" + id, "expectedVersion": 1,
		})
		// The provisioned server reserves its own wallet hold, so every later
		// quote for the same org reports a larger required balance and hold.
		a.requiredBalance += 500000
		a.trafficHold += 1000
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/resources/"):
		id := strings.TrimPrefix(r.URL.Path, "/v1/resources/")
		writeData(w, http.StatusOK, map[string]any{
			"id": id, "kind": "compute.instance", "version": 1, "labels": map[string]string{},
			"status": map[string]any{
				"phase": "running", "powerState": "running",
				"ips": []map[string]any{{"address": "192.0.2.10", "version": 4, "isPrimary": true}},
			},
		})
	default:
		http.NotFound(w, r)
	}
}

func (a *quoteWalletAPI) quote() map[string]any {
	digest := strings.Repeat("a", 64)
	return map[string]any{
		"action": "create", "resourceId": nil, "providerKey": "upstream", "planProviderId": "small",
		"canonicalImageCode": "ubuntu:24.04", "canonicalLocationCode": "global:US:city",
		"unitPriceMicros": 12000, "unitPriceMinor": 1.2, "currency": "USD",
		"effectiveFrom": 1, "effectiveTo": nil, "quotedAt": a.quotedAt, "billingUnit": "active_hour",
		"terms":       map[string]any{"version": "2026-01", "digest": digest, "url": "https://example.invalid/terms"},
		"providerAup": map[string]any{"provider": "upstream", "url": "https://example.invalid/aup"},
		"traffic": map[string]any{
			"includedBytes": "1000000000", "proration": "hourly", "policyOptions": []string{"pay"},
			"overage": map[string]any{"customerMicros": "2000", "unitBytes": "1000000"},
		},
		"trafficHoldMicros": a.trafficHold, "trafficOveragePolicy": "pay",
		"minimumBilledHours": 2, "minimumChargeMicros": 24000,
		"billabilityPolicy": map[string]any{"id": "policy", "digest": digest, "payload": map[string]any{}},
		"commercialAcceptance": map[string]any{
			"accepted": true, "providerAupDigest": digest, "termsVersionId": "2026-01", "termsDigest": digest,
			"billabilityPolicyId": "policy", "billabilityPolicyDigest": digest, "trafficOveragePolicy": "pay",
			"monthlyCapMicros": 8000000, "monthlyCapRule": "utc_calendar_month_v1",
		},
		"monthlyCapMicros": 8000000, "monthlyCapRule": "utc_calendar_month_v1",
		"requiredBalanceMicros": a.requiredBalance,
	}
}

func quoteWalletServerConfig(hostname string) serverModel {
	return serverModel{
		Provider:            types.StringValue("upstream"),
		Plan:                types.StringValue("small"),
		Location:            types.StringValue("global:US:city"),
		Image:               types.StringValue("ubuntu:24.04"),
		Hostname:            types.StringValue(hostname),
		SSHKeyIDs:           types.SetNull(types.StringType),
		Labels:              types.MapNull(types.StringType),
		CreationToken:       types.StringNull(),
		AcceptQuote:         types.BoolValue(true),
		ExpectedFingerprint: types.StringNull(),
		Settlement:          types.Int64Null(),
		CreateTimeout:       types.Int64Null(),
		DeleteTimeout:       types.Int64Null(),
	}
}

// configFor builds the tfsdk.Config value a plan request carries.
func configFor(t *testing.T, sch schema.Schema, model any) tfsdk.Config {
	t.Helper()
	return tfsdk.Config{Schema: sch, Raw: stateFor(t, sch, model).Raw}
}

// planQuoteWalletServer runs the real ModifyPlan, which records the planned
// quote fingerprint, and returns the planned model Terraform would hand to
// apply.
func planQuoteWalletServer(t *testing.T, r *serverResource, hostname string) serverModel {
	t.Helper()
	sch := schemaFor(t, r)
	config := quoteWalletServerConfig(hostname)
	resp := resource.ModifyPlanResponse{Plan: planFor(t, sch, config)}
	r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{
		Config: configFor(t, sch, config), Plan: planFor(t, sch, config), State: nullState(t, sch),
	}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("plan %s: %v", hostname, resp.Diagnostics)
	}
	var planned serverModel
	if diags := resp.Plan.Get(context.Background(), &planned); diags.HasError() {
		t.Fatalf("planned model %s: %v", hostname, diags)
	}
	return planned
}

func applyQuoteWalletServer(t *testing.T, r *serverResource, planned serverModel) serverModel {
	t.Helper()
	sch := schemaFor(t, r)
	resp := resource.CreateResponse{State: stateFor(t, sch, planned)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, planned)}, &resp)
	for _, d := range resp.Diagnostics {
		if d.Severity() == diag.SeverityError {
			t.Fatalf("create %s: %s: %s", planned.Hostname.ValueString(), d.Summary(), d.Detail())
		}
	}
	var state serverModel
	if diags := resp.State.Get(context.Background(), &state); diags.HasError() {
		t.Fatalf("state %s: %v", planned.Hostname.ValueString(), diags)
	}
	return state
}

// TestServerSecondCreateSurvivesWalletDrift pins WS-10a / P-CRIT-30a at the
// provider level. Two servers are planned against the same wallet state; the
// first apply moves the org-wide wallet projection; the second apply then
// refreshes its quote during Create. The refreshed quote differs only in
// requiredBalanceMicros / trafficHoldMicros / quotedAt, so it must not fail
// with "Commercial quote changed".
func TestServerSecondCreateSurvivesWalletDrift(t *testing.T) {
	api := &quoteWalletAPI{requiredBalance: 100000, trafficHold: 50000}
	r := &serverResource{client: unitClient(t, api.serve)}

	firstPlan := planQuoteWalletServer(t, r, "first-server")
	secondPlan := planQuoteWalletServer(t, r, "second-server")
	if firstPlan.QuoteHash.IsNull() || firstPlan.QuoteHash.IsUnknown() {
		t.Fatal("the first plan recorded no quote fingerprint")
	}
	if firstPlan.QuoteHash != secondPlan.QuoteHash {
		t.Fatalf("two plans recorded different fingerprints from the same wallet state: %s vs %s",
			firstPlan.QuoteHash.ValueString(), secondPlan.QuoteHash.ValueString())
	}

	firstState := applyQuoteWalletServer(t, r, firstPlan)
	secondState := applyQuoteWalletServer(t, r, secondPlan)

	if got := firstState.ID.ValueString(); got != "server-1" {
		t.Fatalf("first server id = %q", got)
	}
	if got := secondState.ID.ValueString(); got != "server-2" {
		t.Fatalf("second server id = %q", got)
	}
	if secondState.QuoteHash != secondPlan.QuoteHash {
		t.Fatalf("the second server did not keep its planned fingerprint: %s vs %s",
			secondState.QuoteHash.ValueString(), secondPlan.QuoteHash.ValueString())
	}

	api.mu.Lock()
	defer api.mu.Unlock()
	if api.created != 2 {
		t.Fatalf("provisioned %d servers, want 2", api.created)
	}
	if len(api.quoteWallets) != 4 {
		t.Fatalf("served %d quotes, want 4 (two plans and two creates): %v", len(api.quoteWallets), api.quoteWallets)
	}
	if api.quoteWallets[0] == api.quoteWallets[3] {
		t.Fatalf("the wallet state did not move between plan and the second create: %v", api.quoteWallets)
	}
}
