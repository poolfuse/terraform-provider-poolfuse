package provider

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestByokLeaseUnknownOutcomeNamesTheKeyAndHowToRecheck pins finding 2: a create
// whose every replay loses the response must not leave the user with a bare
// "outcome unknown". Terraform discards the provider private state when the apply
// fails, so the next apply mints a new creation_token and idempotency key while
// the API may already hold a lease under the failed key. The diagnostic must name
// that key, say to check the dashboard/CLI (or list leases) before re-applying,
// and point out that an explicit creation_token makes a retry idempotent.
func TestByokLeaseUnknownOutcomeNamesTheKeyAndHowToRecheck(t *testing.T) {
	var posts atomic.Int32
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/public/catalog/providers" {
			// ServerTime reads the API clock from the Date header.
			w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		posts.Add(1)
		panic(http.ErrAbortHandler)
	})
	r := &byokLeaseResource{client: c}
	sch := schemaFor(t, r)
	plan := byokLeaseModel{
		CreationToken: types.StringValue("6424e436-5c0d-4c65-840f-40388e78c572"),
		CredentialID:  types.StringValue(byokRelayID), PlanID: types.StringValue("cx22"),
		ImageID: types.StringValue("42"), Region: types.StringValue("fsn1"),
		TTLSeconds: types.Int64Value(900), MaxUSD: types.StringValue("1.00"),
		Hostname: types.StringValue("byok-lease"),
		SSHKeys:  types.ListNull(types.StringType), Labels: types.MapNull(types.StringType),
		byokAccessModel: byokAccessModel{SSHPublicKeys: types.ListNull(types.StringType), Password: types.StringValue("abcdefghijklmnopqrstuvwx")},
	}
	resp := resource.CreateResponse{State: stateFor(t, sch, plan)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, plan), Config: configFor(t, sch, plan)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a create with no confirmed outcome reported success")
	}
	if got := posts.Load(); got != 3 {
		t.Errorf("the create made %d POSTs, want 3 replay attempts", got)
	}
	text := resp.Diagnostics.Errors()[0].Summary() + ": " + resp.Diagnostics.Errors()[0].Detail()
	for _, want := range []string{
		"outcome unknown for idempotency key ",
		"A lease may already exist under idempotency key ",
		"Check the PoolFuse dashboard or CLI (or list leases) for it before applying again",
		"Setting an explicit creation_token in the configuration makes re-applies idempotent across failed applies",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("unknown-outcome diagnostic does not contain %q: %s", want, text)
		}
	}
	key := regexp.MustCompile(`idempotency key ([0-9a-f-]{36})`).FindStringSubmatch(text)
	if key == nil {
		t.Fatalf("unknown-outcome diagnostic names no key: %s", text)
	}
	if _, err := uuid.Parse(key[1]); err != nil {
		t.Errorf("idempotency key %q is not a UUID: %v", key[1], err)
	}
}
