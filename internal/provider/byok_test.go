package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

const (
	byokServerAddress    = "monovps_byok_server.test"
	byokLeaseAddress     = "monovps_byok_lease.test"
	byokPlacementAddress = "data.monovps_byok_placement.test"
	byokRelayID          = "aaaaaaaa-1111-1111-1111-111111111111"
	byokCustodialID      = "bbbbbbbb-1111-1111-1111-111111111111"
	byokTestServerID     = "cccccccc-1111-1111-1111-111111111111"
	byokTestLeaseID      = "l0000000000000000000000000000001"
)

func TestByokPasswordValidationRedactsInput(t *testing.T) {
	const invalid = "invalid-password-fixture"
	var resp validator.StringResponse
	byokPasswordValidator{}.ValidateString(t.Context(), validator.StringRequest{
		Path: path.Root("password"), ConfigValue: types.StringValue(invalid),
	}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("invalid password was accepted")
	}
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary(), invalid) || strings.Contains(d.Detail(), invalid) {
			t.Fatal("password was included in diagnostics")
		}
	}
}

func TestAccByokLifecycle(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	configureFakeAPI(t, f)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{
				Config: byokLifecycleConfig("stopped"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("monovps_byok_credential.custodial", "status", "validated"),
					resource.TestCheckResourceAttr("monovps_byok_credential.custodial", "validate", "true"),
					resource.TestCheckResourceAttr("monovps_byok_credential.relay", "status", "validated"),
					resource.TestCheckResourceAttr("data.monovps_byok_credentials.test", "credentials.#", "2"),
					resource.TestCheckResourceAttr(byokPlacementAddress, "top_match.plan_provider_id", "cx23"),
					resource.TestCheckResourceAttr(byokPlacementAddress, "candidates.0.price.hourly_micros", "12000"),
					resource.TestCheckResourceAttr(byokPlacementAddress, "candidates.0.specs.ipv6_included", "false"),
					resource.TestCheckNoResourceAttr(byokPlacementAddress, "candidates.0.specs.ipv4_included"),
					resource.TestCheckResourceAttr("data.monovps_byok_placement.empty", "candidates.#", "0"),
					resource.TestCheckNoResourceAttr("data.monovps_byok_placement.empty", "top_match"),
					resource.TestCheckResourceAttr(byokServerAddress, "id", byokTestServerID),
					resource.TestCheckResourceAttr(byokServerAddress, "phase", "stopped"),
					resource.TestCheckResourceAttr(byokServerAddress, "provider_instance_id", "instance-1"),
					resource.TestCheckResourceAttr(byokServerAddress, "ipv6", "2001:db8::1"),
					resource.TestCheckResourceAttr(byokLeaseAddress, "id", byokTestLeaseID),
					resource.TestCheckResourceAttr(byokLeaseAddress, "provider_key", "hetzner"),
					resource.TestCheckResourceAttr(byokLeaseAddress, "state", "running"),
					resource.TestCheckResourceAttr(byokLeaseAddress, "ipv4", "192.0.2.2"),
					resource.TestCheckResourceAttr(byokLeaseAddress, "absence_confirmed", "false"),
					resource.TestCheckResourceAttr(byokLeaseAddress, "reserved_usd", "0.0120"),
					resource.TestCheckNoResourceAttr(byokLeaseAddress, "consumed_usd"),
				),
			},
			{
				Config: byokLifecycleConfig("running"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(byokServerAddress, "id", byokTestServerID),
					resource.TestCheckResourceAttr(byokServerAddress, "phase", "running"),
				),
			},
			{
				Config: byokLifecycleConfig("stopped"),
				Check:  resource.TestCheckResourceAttr(byokServerAddress, "phase", "stopped"),
			},
			{
				// A label-only change must update in place, not replace a running
				// server (POST /v1/byok/servers/{id}/labels).
				Config: byokLifecycleConfigEnv("stopped", "prod"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(byokServerAddress, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(byokServerAddress, "id", byokTestServerID),
					resource.TestCheckResourceAttr(byokServerAddress, "labels.env", "prod"),
				),
			},
			{
				// The read API returns the identity but never the create-only
				// secrets, so import recovers those and this plan stays empty.
				ResourceName: "monovps_byok_credential.relay", ImportState: true, ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"creation_token", "relay_url", "relay_key_id", "hetzner_marker", "config_json", "credential_json", "validate"},
			},
			{
				ResourceName: "monovps_byok_credential.custodial", ImportState: true, ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"creation_token", "relay_url", "relay_key_id", "hetzner_marker", "config_json", "credential_json", "validate"},
			},
			{
				ResourceName: byokServerAddress, ImportState: true, ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"creation_token", "labels", "volume_ids", "ssh_public_keys"},
				// Import must not backfill a generated token into the visible
				// attribute: the next plan stays empty instead of replacing.
				Check: resource.TestCheckNoResourceAttr(byokServerAddress, "creation_token"),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.credentials) != 0 || f.validations != 1 || f.serverCreates != 1 ||
				!slices.Equal(f.actions, []string{"stop", "start", "stop", "terminate"}) ||
				f.leaseDeleteReads != 2 || f.leaseCreates != 1 || f.labelUpdates != 1 {
				return fmt.Errorf("unexpected BYOC lifecycle: %d remaining connections, %d validations, %d server creates, actions %v, %d lease creates, %d lease deletion polls",
					len(f.credentials), f.validations, f.serverCreates, f.actions, f.leaseCreates, f.leaseDeleteReads)
			}
			return nil
		},
	})
}

func TestAccByokServerCreateResume(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential), serverLost: 3}
	configureFakeAPI(t, f)
	config := testHeader + `
resource "monovps_byok_server" "test" {
  creation_token  = "9f1c6f0e-0e0a-4a5b-8c1d-1f2e3a4b5c6d"
  credential_id   = "` + byokRelayID + `"
  hostname        = "byok-server"
  region          = "fsn1"
  plan_id         = "cx23"
  image_id        = "ubuntu-24.04"
  ssh_public_keys = ["ssh-ed25519 sample-fake-key"]
  labels          = { env = "test" }
  volume_ids      = ["dddddddd-1111-1111-1111-111111111111"]
  desired_power   = "running"
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{Config: config, ExpectError: regexp.MustCompile("outcome unknown for idempotency key")},
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr(byokServerAddress, "id", byokTestServerID),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.serverCreates != 1 {
				return fmt.Errorf("resume created %d servers across %d create calls", f.serverCreates, f.serverCreateCalls)
			}
			return nil
		},
	})
}

func TestAccByokLeaseCreateResume(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential), leaseLost: 3}
	configureFakeAPI(t, f)
	config := testHeader + `
resource "monovps_byok_lease" "test" {
  creation_token = "c3d4e5f6-a7b8-4c9d-8e0f-1a2b3c4d5e6f"
  credential_id  = "` + byokRelayID + `"
  hostname       = "byok-lease"
  region         = "fsn1"
  plan_id        = "cx23"
  image_id       = "ubuntu-24.04"
  password       = "abcdefghijklmnopqrstuvwx"
  ttl_seconds    = 900
  max_usd        = "0.120"
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{Config: config, ExpectError: regexp.MustCompile("outcome unknown for idempotency key")},
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr(byokLeaseAddress, "id", byokTestLeaseID),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.leaseCreates != 1 {
				return fmt.Errorf("resume created %d leases across %d create calls", f.leaseCreates, f.leaseCreateCalls)
			}
			return nil
		},
	})
}

// TestAccByokLeaseNativeAliases pins decision §11 r9(b) and (c) end to end: a
// lease written only with hcloud_server / digitalocean_droplet spellings, and a
// cloud instead of a credential_id, applies once with the native slugs passed
// through unchanged and then plans empty.
func TestAccByokLeaseNativeAliases(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	f.checkLease = func(spec client.ByokLeaseSpec) {
		if spec.CredentialID != byokRelayID || spec.Hostname != "drop-in" ||
			spec.PlanID != "cpx22" || spec.ImageID != "debian-13" || spec.Region != "fsn1" ||
			spec.TTLSeconds != 3600 || spec.MaxUSD != "0.120" ||
			len(spec.SSHPublicKeys) != 1 || spec.Password != "" ||
			spec.Labels["env"] != "test" || spec.UserData != "#cloud-config\n" {
			f.t.Errorf("unexpected native-alias lease payload: %+v", spec)
		}
	}
	configureFakeAPI(t, f)
	credentialConfig := testHeader + `
resource "monovps_byok_credential" "relay" {
  provider_key = "hetzner"
  label        = "relay"
  kind         = "customer_relay"
  relay_url      = "https://relay.test.workers.dev"
  relay_key_id   = "` + strings.Repeat("a", 64) + `"
  hetzner_marker = "11111111-2222-4333-8444-555555555555"
}
`
	// The lease is the drop-in replacement for an hcloud_server block: no
	// credential_id and no creation_token are written by the user.
	leaseConfig := credentialConfig + `
resource "monovps_byok_lease" "test" {
  cloud       = "hetzner"
  name        = "drop-in"
  server_type = "cpx22"
  image       = "debian-13"
  location    = "fsn1"
  ssh_keys    = ["ssh-ed25519 sample-fake-key"]
  user_data   = "#cloud-config\n"
  labels      = { env = "test" }
  ttl         = "1h"
  max_usd     = "0.120"
  depends_on  = [monovps_byok_credential.relay]
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{Config: credentialConfig},
			{
				Config: leaseConfig,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(byokLeaseAddress, "credential_id", byokRelayID),
					resource.TestCheckResourceAttr(byokLeaseAddress, "hostname", "drop-in"),
					resource.TestCheckResourceAttr(byokLeaseAddress, "plan_id", "cpx22"),
					resource.TestCheckResourceAttr(byokLeaseAddress, "image_id", "debian-13"),
					resource.TestCheckResourceAttr(byokLeaseAddress, "region", "fsn1"),
					resource.TestCheckResourceAttr(byokLeaseAddress, "ttl_seconds", "3600"),
					resource.TestCheckResourceAttr(byokLeaseAddress, "id", byokTestLeaseID),
				),
			},
			{
				Config:           leaseConfig,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.leaseCreates != 1 {
				return fmt.Errorf("aliases created %d leases", f.leaseCreates)
			}
			return nil
		},
	})
}

func byokLifecycleConfig(power string) string {
	return byokLifecycleConfigEnv(power, "test")
}

func byokLifecycleConfigEnv(power, env string) string {
	return testHeader + fmt.Sprintf(`
resource "monovps_byok_credential" "relay" {
  provider_key = "hetzner"
  label        = "relay"
  kind         = "customer_relay"
  relay_url      = "https://relay.test.workers.dev"
  relay_key_id   = %q
  hetzner_marker = "11111111-2222-4333-8444-555555555555"
}

resource "monovps_byok_credential" "custodial" {
  provider_key    = "linode"
  label           = "custodial"
  kind            = "custodial"
  config_json     = jsonencode({ project = "fixture" })
  credential_json = jsonencode({ token = "fixture" })
}

data "monovps_byok_credentials" "test" {
  depends_on = [monovps_byok_credential.relay, monovps_byok_credential.custodial]
}

data "monovps_byok_placement" "test" {
  credential_ids = [monovps_byok_credential.relay.id, monovps_byok_credential.custodial.id]
  requirements = {
    image_family  = "ubuntu"
    ipv4_required = false
  }
}

data "monovps_byok_placement" "empty" {
  credential_id = monovps_byok_credential.relay.id
  requirements  = { image_family = "not-available" }
}

resource "monovps_byok_server" "test" {
  creation_token  = "9f1c6f0e-0e0a-4a5b-8c1d-1f2e3a4b5c6d"
  credential_id   = data.monovps_byok_placement.test.top_match.credential_id
  hostname        = "byok-server"
  region          = "fsn1"
  plan_id         = data.monovps_byok_placement.test.top_match.plan_provider_id
  image_id        = "ubuntu-24.04"
  ssh_public_keys = ["ssh-ed25519 sample-fake-key"]
  labels          = { env = %q }
  volume_ids      = ["dddddddd-1111-1111-1111-111111111111"]
  desired_power   = %q
}

resource "monovps_byok_lease" "test" {
  creation_token = "c3d4e5f6-a7b8-4c9d-8e0f-1a2b3c4d5e6f"
  credential_id = monovps_byok_credential.relay.id
  hostname      = "byok-lease"
  region        = "fsn1"
  plan_id       = "cx23"
  image_id      = "ubuntu-24.04"
  password      = "abcdefghijklmnopqrstuvwx"
  ttl_seconds   = 900
  max_usd       = "0.120"
}
`, strings.Repeat("a", 64), env, power)
}

// fakeByokAPI serves the BYOC shapes from the MonoVPS OpenAPI document:
// GET/POST /v1/byok/credentials (ByokCredentialListResponse, credential
// metadata), POST /v1/byok/placements/search, and the ByokServer and
// ByokLease request/response schemas (api/openapi.yaml).
type fakeByokAPI struct {
	t                 *testing.T
	mu                sync.Mutex
	credentials       map[string]client.ByokCredential
	validations       int
	serverCreates     int
	serverCreateCalls int
	serverLost        int
	serverKey         string
	server            client.ByokServer
	actions           []string
	leaseCreates      int
	leaseCreateCalls  int
	leaseLost         int
	leaseKey          string
	leaseReads        int
	leaseDeleteReads  int
	leaseDeleting     bool
	// leaseCeilings overrides reserve.maxUsd per created lease (1-based), so a
	// replacement can report a different ceiling from the lease it replaced.
	leaseCeilings []string
	// leaseBodies records each lease create body by field, so a test can assert
	// a field the configuration omits is absent from the request, not empty.
	leaseBodies  []map[string]json.RawMessage
	labelUpdates int
	checkLease   func(client.ByokLeaseSpec)
	// server404, lease404, action404 and leaseDelete404 make the corresponding
	// routes answer with the given 404 shape (html, route or typed).
	server404      string
	lease404       string
	action404      string
	leaseDelete404 string
	// serverGetFails answers that many server GETs with 500, modelling a
	// readiness poll that fails after the POST created the server.
	serverGetFails int
}

func (f *fakeByokAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path != "/v1/public/catalog/providers" &&
		(r.Header.Get("X-Tenant-Id") != "fake-key" || len(r.Header.Get("X-Signature")) != 64) {
		f.t.Errorf("unsigned request: %s %s", r.Method, r.URL)
	}
	if (r.Method == http.MethodPost && r.URL.Path != "/v1/byok/placements/search") || r.Method == http.MethodDelete {
		key, err := uuid.Parse(r.Header.Get("Idempotency-Key"))
		if err != nil || key.Version() != 4 {
			f.t.Errorf("invalid idempotency key: %s %s", r.Method, r.URL)
		}
	}
	now := time.Now().UnixMilli()
	createdAt, validatedAt := now, now+1
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/public/catalog/providers":
		f.json(w, http.StatusOK, map[string]any{"data": []any{}})
	case "POST /v1/byok/credentials":
		var spec client.ByokCredentialSpec
		f.decode(r, &spec)
		conn := client.ByokCredential{ID: byokRelayID, ProviderKey: spec.ProviderKey, Label: spec.Label,
			Kind: spec.Kind, Status: "validated", CreatedAt: &createdAt}
		if spec.Kind == "" {
			conn.ID, conn.Kind, conn.Status = byokCustodialID, "custodial", "pending_validation"
			if len(spec.Config) == 0 || len(spec.Credential) == 0 {
				f.t.Error("missing custodial payload")
			}
		} else if spec.Relay == nil || spec.Relay.URL != "https://relay.test.workers.dev" || len(spec.Credential) != 0 {
			f.t.Error("invalid relay payload")
		} else if (spec.ProviderKey == "hetzner") != (spec.HetznerMarker != "") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"errors":[{"code":"bad_request","detail":"A Hetzner relay requires its identity marker"}]}`)
			return
		}
		f.credentials[conn.ID] = conn
		f.data(w, http.StatusCreated, conn)
	case "POST /v1/byok/credentials/" + byokCustodialID + "/validate":
		f.validations++
		conn := f.credentials[byokCustodialID]
		conn.Status, conn.ValidatedAt = "validated", &validatedAt
		f.credentials[conn.ID] = conn
		f.data(w, http.StatusOK, conn)
	case "GET /v1/byok/credentials":
		items := make([]client.ByokCredential, 0, len(f.credentials))
		for _, id := range []string{byokRelayID, byokCustodialID} {
			if v, ok := f.credentials[id]; ok {
				items = append(items, v)
			}
		}
		f.json(w, http.StatusOK, map[string]any{"data": items, "nextCursor": nil})
	case "DELETE /v1/byok/credentials/" + byokRelayID, "DELETE /v1/byok/credentials/" + byokCustodialID:
		id := strings.TrimPrefix(r.URL.Path, "/v1/byok/credentials/")
		delete(f.credentials, id)
		f.data(w, http.StatusOK, client.ByokCredential{ID: id, Status: "deleted"})
	case "POST /v1/byok/placements/search":
		var search client.ByokPlacementSearch
		f.decode(r, &search)
		if search.CredentialID == byokRelayID && search.Requirements.ImageFamily == "not-available" {
			f.json(w, http.StatusOK, map[string]any{"candidates": []any{}, "excluded": []any{}})
			return
		}
		if !slices.Equal(search.CredentialIDs, []string{byokRelayID, byokCustodialID}) ||
			search.Requirements.IPv4Required == nil || *search.Requirements.IPv4Required {
			f.t.Errorf("unexpected placement wire request: %+v", search)
		}
		f.json(w, http.StatusOK, json.RawMessage(`{"candidates":[{"credentialId":"`+byokRelayID+`","providerKey":"hetzner","planProviderId":"cx23","providerLocationId":"fsn1","canonicalLocationCode":"hetzner:fsn1","canonicalImageCode":"ubuntu:24.04","planId":11,"locationId":12,"imageId":13,"region":null,"location":{"slug":null,"name":"Falkenstein"},"price":{"hourlyMicros":12000,"currency":"USD"},"specs":{"ipv4Included":"unknown","ipv6Included":false},"performance":{"score":null,"method":"sysbench-events/s","source":"unknown"}}],"excluded":[]}`))
	case "POST /v1/byok/servers":
		var spec client.ByokServerSpec
		f.decode(r, &spec)
		key := r.Header.Get("Idempotency-Key")
		if f.serverKey != "" && key != f.serverKey {
			f.t.Error("server create changed its idempotency key")
		}
		f.serverKey = key
		f.serverCreateCalls++
		if f.serverCreateCalls <= f.serverLost {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if spec.CredentialID != byokRelayID || spec.PlanID != "cx23" || len(spec.SSHPublicKeys) != 1 ||
			spec.Labels["env"] != "test" || len(spec.VolumeIDs) != 1 || spec.Password != "" {
			f.t.Error("unexpected server request")
		}
		f.serverCreates++
		f.server = client.ByokServer{
			ID: byokTestServerID, CredentialID: spec.CredentialID, Hostname: spec.Hostname, Region: spec.Region,
			PlanID: spec.PlanID, ImageID: spec.ImageID, Action: "create", OperationID: "op-create", Phase: "running",
			CreatedAt: &createdAt, Labels: spec.Labels,
		}
		f.data(w, http.StatusAccepted, client.ByokServerOperation{ID: f.server.ID, OperationID: f.server.OperationID})
	case "GET /v1/byok/servers/" + byokTestServerID:
		if f.serverGetFails > 0 {
			f.serverGetFails--
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if f.server404 != "" {
			write404Kind(w, f.server404)
			return
		}
		raw, err := json.Marshal(f.server)
		if err != nil {
			f.t.Error(err)
		}
		var server map[string]any
		if err := json.Unmarshal(raw, &server); err != nil {
			f.t.Error(err)
		}
		if f.server.Phase != "terminated" {
			server["instance"] = map[string]any{
				"providerInstanceId": "instance-1", "addresses": []client.IP{{Address: "192.0.2.1", Version: 4, IsPrimary: true}, {Address: "2001:db8::1", Version: 6, IsPrimary: true}},
			}
		}
		f.data(w, http.StatusOK, server)
	case "POST /v1/byok/servers/" + byokTestServerID + "/labels":
		// src/modules/byok/routes.ts: in-place labels, body {labels}, 200 with
		// the refreshed serverMetadata.
		var req struct {
			Labels map[string]string `json:"labels"`
		}
		f.decode(r, &req)
		f.labelUpdates++
		f.server.Labels = req.Labels
		// src/modules/byok/routes.ts: serverMetadata() includes `instance` from
		// the stored snapshot, so the label response is a full refresh.
		raw, err := json.Marshal(f.server)
		if err != nil {
			f.t.Error(err)
		}
		var server map[string]any
		if err := json.Unmarshal(raw, &server); err != nil {
			f.t.Error(err)
		}
		server["instance"] = map[string]any{
			"providerInstanceId": "instance-1", "addresses": []client.IP{{Address: "192.0.2.1", Version: 4, IsPrimary: true}, {Address: "2001:db8::1", Version: 6, IsPrimary: true}},
		}
		f.data(w, http.StatusOK, server)
	case "POST /v1/byok/servers/" + byokTestServerID + "/actions":
		if f.action404 != "" {
			write404Kind(w, f.action404)
			return
		}
		var req struct{ Action string }
		f.decode(r, &req)
		f.actions = append(f.actions, req.Action)
		f.server.Action = req.Action
		f.server.OperationID = fmt.Sprintf("op-%d", len(f.actions))
		f.server.Phase = map[string]string{"start": "running", "stop": "stopped", "terminate": "terminated"}[req.Action]
		f.data(w, http.StatusAccepted, client.ByokServerOperation{ID: f.server.ID, OperationID: f.server.OperationID})
	case "POST /v1/byok/leases":
		var spec client.ByokLeaseSpec
		body := f.decodeBody(r, &spec)
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			f.t.Error(err)
		}
		f.leaseBodies = append(f.leaseBodies, fields)
		key := r.Header.Get("Idempotency-Key")
		if f.leaseKey != "" && key != f.leaseKey {
			f.t.Error("lease create changed its idempotency key")
		}
		f.leaseKey = key
		f.leaseCreateCalls++
		if f.leaseCreateCalls <= f.leaseLost {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		// A delete may be followed by a create (replacement), so the next lease
		// starts from a clean lifecycle.
		f.leaseDeleting, f.leaseDeleteReads, f.leaseReads = false, 0, 0
		if f.checkLease != nil {
			f.checkLease(spec)
		} else if spec.CredentialID != byokRelayID || spec.MaxUSD != "0.120" || spec.TTLSeconds != 900 ||
			spec.Password != "abcdefghijklmnopqrstuvwx" || len(spec.SSHPublicKeys) != 0 {
			f.t.Error("unexpected lease create payload")
		}
		f.leaseCreates++
		f.lease(w, http.StatusAccepted, "provisioning", false)
	case "GET /v1/byok/leases":
		f.json(w, http.StatusOK, map[string]any{"data": []any{}, "nextCursor": nil})
	case "GET /v1/byok/leases/" + byokTestLeaseID:
		if f.lease404 != "" {
			write404Kind(w, f.lease404)
			return
		}
		if f.leaseDeleting {
			f.leaseDeleteReads++
			f.lease(w, http.StatusOK, "deleted", f.leaseDeleteReads == 2)
			return
		}
		f.leaseReads++
		if f.leaseReads == 1 {
			f.lease(w, http.StatusOK, "provisioning", false)
		} else {
			f.lease(w, http.StatusOK, "running", false)
		}
	case "DELETE /v1/byok/leases/" + byokTestLeaseID:
		if f.leaseDelete404 != "" {
			write404Kind(w, f.leaseDelete404)
			return
		}
		if f.lease404 != "" {
			write404Kind(w, f.lease404)
			return
		}
		f.leaseDeleting = true
		// The lease is gone: a following create (a replacement) starts a new
		// lifecycle and legitimately has its own idempotency key.
		f.leaseKey, f.leaseReads = "", 0
		f.lease(w, http.StatusAccepted, "deleting", false)
	default:
		f.t.Errorf("unexpected BYOC request: %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}
}

func (f *fakeByokAPI) lease(w http.ResponseWriter, status int, state string, confirmed bool) {
	serverID := "instance-2"
	ceiling := "1.00"
	if n := f.leaseCreates; n > 0 && len(f.leaseCeilings) > 0 {
		if n > len(f.leaseCeilings) {
			n = len(f.leaseCeilings)
		}
		ceiling = f.leaseCeilings[n-1]
	}
	f.json(w, status, json.RawMessage(`{"lease":`+byokLeasePayloadCeiling(byokTestLeaseID, state, &serverID, confirmed, ceiling)+`}`))
}

func (f *fakeByokAPI) decode(r *http.Request, out any) {
	f.decodeBody(r, out)
}

// decodeBody decodes the request body into out and returns the raw bytes, so a
// test can assert a field the client omits is absent from the request.
func (f *fakeByokAPI) decodeBody(r *http.Request, out any) []byte {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Error(err)
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		f.t.Error(err)
	}
	return body
}

func (f *fakeByokAPI) data(w http.ResponseWriter, status int, v any) {
	f.json(w, status, map[string]any{"data": v})
}

func (f *fakeByokAPI) json(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Date", "Mon, 14 Dec 2026 12:00:00 GMT")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		f.t.Error(err)
	}
}
