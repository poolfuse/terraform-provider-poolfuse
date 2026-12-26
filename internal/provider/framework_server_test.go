package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// frameworkCredentialServer starts the provider through the real protocol server,
// so every RPC goes through the framework's own resource construction. That is
// what makes this test able to catch state kept on a resource object: the
// framework builds a new one for each call.
func frameworkCredentialServer(t *testing.T, handler http.HandlerFunc, posts *atomic.Int32) tfprotov6.ProviderServer {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/byok/credentials" {
			posts.Add(1)
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/public/catalog/providers" {
			w.Header().Set("Date", "Thu, 17 Dec 2026 12:00:00 GMT")
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(api.Close)

	servers, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	config, err := json.Marshal(map[string]any{
		"api_url": api.URL, "api_key_id": "fake-key", "api_secret": "fake-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	configure, err := servers.ConfigureProvider(context.Background(), &tfprotov6.ConfigureProviderRequest{
		TerraformVersion: "1.9.0",
		Config:           &tfprotov6.DynamicValue{JSON: config},
	})
	if err != nil {
		t.Fatalf("configure: %v", err)
	}
	for _, d := range configure.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("configure error: %s: %s", d.Summary, d.Detail)
		}
	}
	return servers
}

// credentialRequest builds the Config and PlannedState for one create, from the
// provider's own schema so a schema change cannot silently break the test.
func credentialRequest(t *testing.T, servers tfprotov6.ProviderServer, token string) (*tfprotov6.DynamicValue, *tfprotov6.DynamicValue, tftypes.Type) {
	t.Helper()
	schemas, err := servers.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	resourceSchema, ok := schemas.ResourceSchemas["monovps_byok_credential"]
	if !ok {
		t.Fatal("monovps_byok_credential schema missing")
	}
	values := map[string]any{
		"provider_key":   "hetzner",
		"label":          "prod",
		"kind":           "customer_relay",
		"relay_url":      "https://relay.test.workers.dev",
		"relay_key_id":   strings.Repeat("a", 64),
		"hetzner_marker": "11111111-2222-4333-8444-555555555555",
		"creation_token": token,
	}
	object := map[string]any{}
	for _, attribute := range resourceSchema.Block.Attributes {
		object[attribute.Name] = values[attribute.Name]
	}
	config, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	planned, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return &tfprotov6.DynamicValue{JSON: config}, &tfprotov6.DynamicValue{JSON: planned}, resourceSchema.ValueType()
}

// TestByokCredentialSharedTokenThroughFrameworkServer pins the registry at the
// level Terraform actually uses: two parallel ApplyResourceChange calls for two
// blocks that share one creation_token. Exactly one create may reach the API.
func TestByokCredentialSharedTokenThroughFrameworkServer(t *testing.T) {
	var posts atomic.Int32
	servers := frameworkCredentialServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/byok/credentials":
			fmt.Fprint(w, `{"data":{"id":"conn-1","providerKey":"hetzner","label":"prod","kind":"customer_relay","status":"validated","createdAt":1700000000000}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/byok/credentials":
			fmt.Fprint(w, `{"data":[],"nextCursor":null}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}, &posts)

	config, planned, objectType := credentialRequest(t, servers, "shared-token-0001")
	prior, err := tfprotov6.NewDynamicValue(objectType, tftypes.NewValue(objectType, nil))
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	responses := make([]*tfprotov6.ApplyResourceChangeResponse, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			resp, err := servers.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
				TypeName:     "monovps_byok_credential",
				PriorState:   &prior,
				Config:       config,
				PlannedState: planned,
			})
			if err != nil {
				t.Errorf("apply %d: %v", i, err)
				return
			}
			responses[i] = resp
		}(i)
	}
	wg.Wait()

	failed := 0
	missing := 0
	for _, resp := range responses {
		if resp == nil {
			continue
		}
		for _, d := range resp.Diagnostics {
			if d.Severity != tfprotov6.DiagnosticSeverityError {
				continue
			}
			failed++
			if strings.Contains(d.Summary, "creation_token") {
				missing++
			} else {
				t.Errorf("unexpected error: %s: %s", d.Summary, d.Detail)
			}
			if strings.Contains(d.Summary+d.Detail, "shared-token-0001") {
				t.Errorf("the diagnostic prints the creation_token: %s: %s", d.Summary, d.Detail)
			}
		}
	}
	if failed != 1 {
		t.Fatalf("expected exactly one of two blocks to fail with the token error, %d failed", failed)
	}
	if missing != 1 {
		t.Fatalf("the failure did not name creation_token: %v", responses)
	}
	if got := posts.Load(); got != 1 {
		t.Fatalf("the shared token reached the API %d times, want 1", got)
	}
}
