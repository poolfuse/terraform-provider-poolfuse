package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func signedByokTestClient(t *testing.T, handler func(http.ResponseWriter, *http.Request, []byte)) *Client {
	t.Helper()
	return testClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if r.Header.Get("X-Tenant-Id") != "id" || r.Header.Get("X-Timestamp") == "" {
			t.Errorf("missing signed headers for %s %s", r.Method, r.URL)
		}
		in, err := signInput(r.Method, "http://"+r.Host+r.URL.RequestURI(), r.Header, body)
		if err != nil || r.Header.Get("X-Signature") != signature("test-secret", in.canonical) {
			t.Errorf("invalid HMAC for %s %s: %v", r.Method, r.URL, err)
		}
		if len(body) > 0 && r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("missing JSON content type for %s", r.URL)
		}
		handler(w, r, body)
	})
}

func expectByokKey(t *testing.T, r *http.Request, key string) {
	t.Helper()
	if got := r.Header.Get("Idempotency-Key"); got != key {
		t.Errorf("idempotency key got %q, want %q", got, key)
	}
}

func TestByokCredentialLifecycle(t *testing.T) {
	keys := map[string]string{}
	for _, name := range []string{"vault", "relay", "validate", "delete"} {
		keys[name] = uuid.NewString()
	}
	var mu sync.Mutex
	var vaultBody []byte
	var vaultCalls, secondPages int
	c := signedByokTestClient(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "POST " + byokCredentials:
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(body, &fields); err != nil {
				t.Error(err)
			}
			switch string(fields["label"]) {
			case `"vault"`:
				expectByokKey(t, r, keys["vault"])
				if string(fields["providerKey"]) != `"linode"` || string(fields["config"]) != "{}" ||
					string(fields["credential"]) != `{"token":"test-token"}` || fields["kind"] != nil || fields["relay"] != nil {
					t.Error("unexpected custodial credential wire payload")
				}
				vaultCalls++
				if vaultCalls == 1 {
					vaultBody = body
					w.WriteHeader(http.StatusConflict)
					fmt.Fprint(w, `{"errors":[{"code":"request_in_progress","detail":"retry"}]}`)
					return
				}
				if string(vaultBody) != string(body) {
					t.Error("custodial retry changed the request")
				}
				fmt.Fprint(w, `{"data":{"id":"vault-id","status":"pending_validation","createdAt":1700000000000,"validatedAt":null}}`)
			case `"relay"`:
				expectByokKey(t, r, keys["relay"])
				if string(fields["kind"]) != `"customer_relay"` || string(fields["hetznerMarker"]) != `"marker"` ||
					string(fields["relay"]) != `{"url":"https://relay.test.workers.dev","keyId":"relay-key"}` ||
					fields["credential"] != nil || fields["config"] != nil {
					t.Error("unexpected customer relay wire payload")
				}
				fmt.Fprint(w, `{"data":{"id":"relay-id","kind":"customer_relay","status":"validated"}}`)
			default:
				t.Error("unexpected credential label")
			}
		case "POST " + byokCredentials + "/vault-id/validate":
			expectByokKey(t, r, keys["validate"])
			if len(body) != 0 {
				t.Error("expected empty validation request")
			}
			fmt.Fprint(w, `{"data":{"id":"vault-id","status":"validated","validatedAt":1700000000001}}`)
		case "GET " + byokCredentials:
			expectByokKey(t, r, "")
			switch cursor := r.URL.Query().Get("cursor"); cursor {
			case "":
				fmt.Fprint(w, `{"data":[{"id":"relay-id","kind":"customer_relay","status":"validated"}],"nextCursor":"cursor/2+"}`)
			case "cursor/2+":
				secondPages++
				fmt.Fprint(w, `{"data":[{"id":"vault-id","status":"validated"}],"nextCursor":null}`)
			default:
				t.Errorf("unexpected cursor %q", cursor)
			}
		case "GET " + byokCredentials + "/relay-id/relay-health":
			fmt.Fprint(w, `{"data":{"identityOk":true,"version":"1.2.3","leaseCapable":true,"reaper":{"ready":true,"alarmArmed":true,"overdue":0,"lastReaperError":null}}}`)
		case "GET " + byokCredentials + "/relay-signing-key":
			fmt.Fprint(w, `{"data":{"id":"signer","publicKey":"public-key","minimumVersion":"1.2.0","connectionId":"connection"}}`)
		case "DELETE " + byokCredentials + "/vault-id":
			expectByokKey(t, r, keys["delete"])
			fmt.Fprint(w, `{"data":{"id":"vault-id","status":"deleted"}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			notFoundEnvelope(w)
		}
	})
	ctx := t.Context()
	vault, err := c.CreateByokCredential(ctx, ByokCredentialSpec{
		ProviderKey: "linode", Label: "vault", Kind: "custodial", Credential: json.RawMessage(`{"token":"test-token"}`),
	}, keys["vault"])
	if err != nil || vault.ID != "vault-id" || vault.ValidatedAt != nil || vault.CreatedAt == nil {
		t.Fatalf("create custodial credential: %+v, %v", vault, err)
	}
	vault, err = c.ValidateByokCredential(ctx, vault.ID, keys["validate"])
	if err != nil || vault.Status != "validated" || vault.ValidatedAt == nil || *vault.ValidatedAt != 1700000000001 {
		t.Fatalf("validate credential: %+v, %v", vault, err)
	}
	relay, err := c.CreateByokCredential(ctx, ByokCredentialSpec{
		ProviderKey: "hetzner", Label: "relay", Kind: "customer_relay",
		Relay: &ByokRelay{URL: "https://relay.test.workers.dev", KeyID: "relay-key"}, HetznerMarker: "marker",
	}, keys["relay"])
	if err != nil || relay.ID != "relay-id" {
		t.Fatalf("create relay credential: %+v, %v", relay, err)
	}
	credentials, err := c.ListByokCredentials(ctx)
	if err != nil || len(credentials) != 2 || credentials[1].ID != "vault-id" {
		t.Fatalf("list credentials: %+v, %v", credentials, err)
	}
	if found, err := c.GetByokCredentialByID(ctx, "vault-id"); err != nil || found.ID != "vault-id" {
		t.Fatalf("lookup credential: %+v, %v", found, err)
	}
	if _, err := c.GetByokCredentialByID(ctx, "missing"); !IsNotFound(err) {
		t.Fatalf("missing credential: %v", err)
	}
	health, err := c.GetByokRelayHealth(ctx, relay.ID)
	if err != nil || !health.IdentityOK || health.Reaper == nil || !health.Reaper.Ready {
		t.Fatalf("relay health: %+v, %v", health, err)
	}
	key, err := c.GetByokRelaySigningKey(ctx)
	if err != nil || key.ID != "signer" || key.ConnectionID != "connection" {
		t.Fatalf("relay signing key: %+v, %v", key, err)
	}
	if err := c.DeleteByokCredential(ctx, vault.ID, keys["delete"]); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if vaultCalls != 2 || secondPages != 3 {
		t.Fatalf("got %d credential writes and %d second pages", vaultCalls, secondPages)
	}
}

func TestByokPlacementSearch(t *testing.T) {
	for _, multiple := range []bool{false, true} {
		for _, matches := range []bool{false, true} {
			t.Run(fmt.Sprintf("multiple=%t/matches=%t", multiple, matches), func(t *testing.T) {
				ipv4 := false
				query := ByokPlacementSearch{Sort: "performance", Requirements: ByokPlacementRequirements{
					ImageFamily: "ubuntu", Architecture: "arm64", IPv4Required: &ipv4, MinVCPUs: 2,
				}}
				if multiple {
					query.CredentialIDs = []string{"credential-1", "credential-2"}
				} else {
					query.CredentialID = "credential-1"
				}
				c := signedByokTestClient(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
					if r.Method != http.MethodPost || r.URL.Path != "/v1/byok/placements/search" {
						t.Errorf("unexpected placement request: %s %s", r.Method, r.URL)
					}
					expectByokKey(t, r, "")
					var got ByokPlacementSearch
					if err := json.Unmarshal(body, &got); err != nil || !reflect.DeepEqual(got, query) {
						t.Errorf("unexpected placement query: %+v, %v", got, err)
					}
					if matches {
						fmt.Fprint(w, `{"candidates":[{"credentialId":"credential-1","planProviderId":"cax11","imageId":13,"specs":{"ipv4Included":"unknown"},"price":{"effectiveHourlyMicros":9100},"performance":{"score":4.25}}],"excluded":[]}`)
					} else {
						fmt.Fprint(w, `{"candidates":[],"excluded":[]}`)
					}
				})
				result, err := c.SearchByokPlacements(t.Context(), query)
				if err != nil || (len(result.Candidates) > 0) != matches {
					t.Fatalf("placement search: %+v, %v", result, err)
				}
				if matches && (result.Candidates[0].PlanProviderID != "cax11" || result.Candidates[0].Price.EffectiveHourlyMicros != 9100) {
					t.Fatalf("placement fields not decoded: %+v", result.Candidates[0])
				}
			})
		}
	}
}

func TestByokServerLifecycle(t *testing.T) {
	keys := map[string]string{}
	for _, action := range []string{"create", "stop", "start", "reboot", "terminate"} {
		keys[action] = uuid.NewString()
	}
	var mu sync.Mutex
	action, phase, previous := "", "", ""
	reads := 0
	c := signedByokTestClient(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "POST " + byokServers:
			expectByokKey(t, r, keys["create"])
			var wire map[string]json.RawMessage
			if err := json.Unmarshal(body, &wire); err != nil || string(wire["volume_ids"]) != `["volume-1"]` ||
				string(wire["sshPublicKeys"]) != `["ssh-ed25519 test-key"]` || wire["password"] != nil ||
				string(wire["labels"]) != `{"env":"test"}` {
				t.Error("unexpected server create payload")
			}
			action, phase, previous = "create", "running", "provisioning"
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"data":{"id":"server-id","operationId":"create-op"}}`)
		case "POST " + byokServers + "/server-id/actions":
			var req struct{ Action string }
			if err := json.Unmarshal(body, &req); err != nil {
				t.Error(err)
			}
			expectByokKey(t, r, keys[req.Action])
			action, previous, reads = req.Action, phase, 0
			phase = map[string]string{"stop": "stopped", "start": "running", "reboot": "running", "terminate": "terminated"}[action]
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprintf(w, `{"data":{"id":"server-id","operationId":"%s-op"}}`, action)
		case "GET " + byokServers + "/server-id":
			expectByokKey(t, r, "")
			reads++
			if reads == 1 {
				fmt.Fprintf(w, `{"data":{"id":"server-id","phase":%q,"operationId":"previous-op","instance":null}}`, previous)
				return
			}
			fmt.Fprintf(w, `{"data":{"id":"server-id","phase":%q,"operationId":"%s-op","action":%q,"instance":{"providerInstanceId":"42","addresses":[{"address":"192.0.2.1","version":4,"isPrimary":false},{"address":"192.0.2.2","version":4,"isPrimary":true},{"address":"2001:db8::1","version":6,"isPrimary":true}]}}}`, phase, action, action)
		case "GET " + byokServers:
			fmt.Fprint(w, `{"data":[{"id":"server-id","phase":"running"}],"nextCursor":null}`)
		default:
			notFoundEnvelope(w)
		}
	})
	ctx := t.Context()
	spec := ByokServerSpec{CredentialID: "relay", Hostname: "machine", Region: "fsn1", PlanID: "cx23", ImageID: "ubuntu-24.04",
		ByokAccess: ByokAccess{SSHPublicKeys: []string{"ssh-ed25519 test-key"}}, Labels: map[string]string{"env": "test"}, VolumeIDs: []string{"volume-1"}}
	op, err := c.CreateByokServer(ctx, spec, keys["create"])
	if err != nil || op.ID != "server-id" || op.OperationID != "create-op" {
		t.Fatalf("create server: %+v, %v", op, err)
	}
	server, err := c.WaitByokServer(ctx, op.ID, "running", op.OperationID)
	if err != nil || server.Instance.ProviderInstanceID != "42" || server.Address(4) != "192.0.2.2" || server.Address(6) != "2001:db8::1" {
		t.Fatalf("wait for server: %+v, %v", server, err)
	}
	servers, err := c.ListByokServers(ctx)
	if err != nil || len(servers) != 1 || servers[0].ID != server.ID {
		t.Fatalf("list servers: %+v, %v", servers, err)
	}
	for _, step := range []struct{ action, phase string }{{"stop", "stopped"}, {"start", "running"}, {"reboot", "running"}, {"terminate", "terminated"}} {
		op, err = c.ByokServerAction(ctx, server.ID, step.action, keys[step.action])
		if err != nil || op.OperationID != step.action+"-op" {
			t.Fatalf("%s server: %+v, %v", step.action, op, err)
		}
		server, err = c.WaitByokServer(ctx, op.ID, step.phase, op.OperationID)
		if err != nil || server.Phase != step.phase {
			t.Fatalf("waiting for %s: %+v, %v", step.phase, server, err)
		}
	}
	if _, err := c.WaitByokServer(ctx, "missing", "terminated", ""); err != nil {
		t.Fatalf("404 while waiting for termination: %v", err)
	}
	if _, err := c.WaitByokServer(ctx, "missing", "running", ""); !IsNotFound(err) {
		t.Fatalf("404 while waiting for start: %v", err)
	}
}

func TestByokLeaseOmitsEmptyMaxUSD(t *testing.T) {
	const id = "l0000000000000000000000000000002"
	c := signedByokTestClient(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		if r.Method != http.MethodPost || r.URL.Path != byokLeases {
			notFoundEnvelope(w)
			return
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			t.Fatal(err)
		}
		if _, present := fields["maxUsd"]; present {
			t.Error("an empty max_usd was serialized instead of letting the key budget apply")
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprintf(w, `{"lease":{"id":%q,"state":"provisioning"}}`, id)
	})
	lease, err := c.CreateByokLease(t.Context(), ByokLeaseSpec{
		CredentialID: "relay", PlanID: "cx23", Region: "fsn1", ImageID: "ubuntu-24.04",
		TTLSeconds: 300, ByokAccess: ByokAccess{Password: "fixture"},
	}, uuid.NewString())
	if err != nil || lease.ID != id {
		t.Fatalf("create lease without max_usd: %+v, %v", lease, err)
	}
}

func TestByokLeaseLifecycle(t *testing.T) {
	createKey, deleteKey := uuid.NewString(), uuid.NewString()
	var mu sync.Mutex
	reads, writes := 0, 0
	deleting := false
	var createBody string
	const id = "l0000000000000000000000000000001"
	leaseJSON := func(state string, confirmed bool) string {
		return fmt.Sprintf(`{"lease":{"id":%q,"state":%q,"absenceConfirmed":%t,"provider":"hetzner","serverId":"42","ipv4":"192.0.2.2","ipv6":null,"expiresAt":"2026-12-01T00:15:00Z","reserve":{"hourlyUsd":"0.0123","maxUsd":"0.100000000000000001","reservedUsd":"0.0123","consumedUsd":null}}}`, id, state, confirmed)
	}
	c := signedByokTestClient(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "POST " + byokLeases:
			expectByokKey(t, r, createKey)
			writes++
			if writes == 1 {
				createBody = string(body)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if string(body) != createBody {
				t.Error("lease retry changed the payload")
			}
			var got ByokLeaseSpec
			if err := json.Unmarshal(body, &got); err != nil || got.MaxUSD != "0.100000000000000001" || got.Password != "fixture" || len(got.SSHPublicKeys) != 0 || got.TTLSeconds != 900 {
				t.Error("lease request fields differ")
			}
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, leaseJSON("provisioning", false))
		case "GET " + byokLeases + "/" + id:
			reads++
			switch {
			case !deleting && reads == 1:
				fmt.Fprint(w, leaseJSON("provisioning", false))
			case !deleting:
				fmt.Fprint(w, leaseJSON("running", false))
			case reads == 1:
				fmt.Fprint(w, leaseJSON("deleting", true))
			case reads == 2:
				fmt.Fprint(w, leaseJSON("deleted", false))
			default:
				fmt.Fprint(w, leaseJSON("deleted", true))
			}
		case "GET " + byokLeases:
			if r.URL.Query().Get("state") != "running" {
				t.Error("missing lease state filter")
			}
			fmt.Fprintf(w, `{"data":[{"id":%q,"state":"running"}],"nextCursor":null}`, id)
		case "DELETE " + byokLeases + "/" + id:
			expectByokKey(t, r, deleteKey)
			reads, deleting = 0, true
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, leaseJSON("deleting", false))
		default:
			notFoundEnvelope(w)
		}
	})
	ctx := t.Context()
	lease, err := c.CreateByokLease(ctx, ByokLeaseSpec{
		CredentialID: "relay", PlanID: "cx23", Region: "fsn1", ImageID: "ubuntu-24.04", MaxUSD: "0.100000000000000001",
		TTLSeconds: 900, ByokAccess: ByokAccess{Password: "fixture"},
	}, createKey)
	if err != nil || lease.ID != id || lease.State != "provisioning" {
		t.Fatalf("create lease: %+v, %v", lease, err)
	}
	lease, err = c.WaitByokLeaseRunning(ctx, id)
	if err != nil || lease.State != "running" || lease.IPv4 != "192.0.2.2" || lease.Reserve.ConsumedUSD != nil || lease.Reserve.ReservedUSD != "0.0123" {
		t.Fatalf("wait for lease: %+v, %v", lease, err)
	}
	leases, err := c.ListByokLeases(ctx, "running")
	if err != nil || len(leases) != 1 || leases[0].ID != id {
		t.Fatalf("list leases: %+v, %v", leases, err)
	}
	lease, err = c.DeleteByokLease(ctx, id, deleteKey)
	if err != nil || lease.ConfirmedDeleted() {
		t.Fatalf("delete lease: %+v, %v", lease, err)
	}
	if err := c.WaitByokLeaseDeleted(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := c.WaitByokLeaseDeleted(ctx, "missing"); !IsNotFound(err) {
		t.Fatalf("404 cannot confirm lease absence: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if writes != 2 || reads != 3 {
		t.Fatalf("got %d create attempts and %d deletion polls", writes, reads)
	}
}

func TestByokUnexpectedResponses(t *testing.T) {
	t.Run("approval pending and credential errors", func(t *testing.T) {
		c := signedByokTestClient(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
			if r.URL.Path == byokCredentials {
				w.WriteHeader(http.StatusUnprocessableEntity)
				fmt.Fprint(w, `{"errors":[{"code":"validation_failed","detail":"secret provider token fixture"}]}`)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"errors":[{"code":"key_policy_approval_pending","detail":"Owner approval needed"}],"meta":{"approvalId":"approve-1","correlationId":"trace-1"}}`)
		})
		_, err := c.CreateByokLease(t.Context(), ByokLeaseSpec{}, uuid.NewString())
		var api *APIError
		if !errors.As(err, &api) || api.Code != "key_policy_approval_pending" || !strings.Contains(err.Error(), "approve-1") || outcomeUnknown(err) {
			t.Fatalf("approval diagnostic: %v", err)
		}
		_, err = c.CreateByokCredential(t.Context(), ByokCredentialSpec{Credential: json.RawMessage(`{"token":"fixture"}`)}, uuid.NewString())
		if !errors.As(err, &api) || api.Code != "validation_failed" || strings.Contains(err.Error(), "fixture") {
			t.Fatalf("credential diagnostic: %v", err)
		}
	})
	t.Run("cursor repeats", func(t *testing.T) {
		c := signedByokTestClient(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			fmt.Fprint(w, `{"data":[],"nextCursor":"loop"}`)
		})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := c.ListByokCredentials(ctx)
		if err == nil || !strings.Contains(err.Error(), "repeated cursor") {
			t.Fatalf("repeated cursor: %v", err)
		}
	})
}

// TestSetByokServerLabelsUpdatesInPlace pins the real in-place label route:
// POST /v1/byok/servers/{id}/labels with a {labels} body and a stable
// idempotency key, not a recreate.
func TestSetByokServerLabelsUpdatesInPlace(t *testing.T) {
	const id = "ssssssss-1111-1111-1111-111111111111"
	var calls int
	c := signedByokTestClient(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != byokServers+"/"+id+"/labels" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Idempotency-Key") == "" {
			t.Error("label update has no idempotency key")
		}
		var fields map[string]any
		if err := json.Unmarshal(body, &fields); err != nil {
			t.Fatal(err)
		}
		if len(fields) != 1 || fields["labels"] == nil {
			t.Errorf("unexpected label body %s", body)
		}
		// serverMetadata() shape from src/modules/byok/routes.ts.
		fmt.Fprintf(w, `{"data":{"id":%q,"credentialId":"cred","hostname":"host","region":"fsn1","planId":"cx22","imageId":"ubuntu-24.04","phase":"running","action":"","operationId":"op","labels":{"env":"prod"}}}`, id)
	})
	updated, err := c.SetByokServerLabels(t.Context(), id, map[string]string{"env": "prod"})
	if err != nil {
		t.Fatalf("set labels: %v", err)
	}
	if updated.ID != id || updated.Labels["env"] != "prod" {
		t.Fatalf("unexpected server: %+v", updated)
	}
	// A repeat with the same labels must replay, not create a second write.
	if _, err := c.SetByokServerLabels(t.Context(), id, map[string]string{"env": "prod"}); err != nil {
		t.Fatalf("second set labels: %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d", calls)
	}
}

// TestByokApprovalErrorCarriesApprovalURL pins that the BYOK write path surfaces
// meta.approvalUrl (enforcement.ts) instead of only the approval ID.
func TestByokApprovalErrorCarriesApprovalURL(t *testing.T) {
	c := signedByokTestClient(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"errors":[{"code":"key_policy_approval_pending","detail":"Account owner approval is required"}],"meta":{"approvalId":"appr-9","approvalUrl":"https://dash.monovps.com/api-keys?approval=appr-9"}}`)
	})
	spec := ByokLeaseSpec{CredentialID: "cred", PlanID: "cx22", Region: "fsn1", ImageID: "ubuntu-24.04", TTLSeconds: 900, MaxUSD: "1.00"}
	_, err := c.CreateByokLease(t.Context(), spec, uuid.NewString())
	if err == nil || !strings.Contains(err.Error(), "https://dash.monovps.com/api-keys?approval=appr-9") {
		t.Fatalf("approval URL is missing from the error: %v", err)
	}
	var api *APIError
	if !errors.As(err, &api) || api.Code != "key_policy_approval_pending" || api.Ambiguous || outcomeUnknown(err) {
		t.Fatalf("approval pending was misreported: %+v", err)
	}
}

// TestCreateSSHKeyAdoptsExistingRow pins the retry after a committed create
// whose response was lost: the tenant+fingerprint unique index answers 409 and
// the provider adopts the row instead of failing to converge.
func TestCreateSSHKeyAdoptsExistingRow(t *testing.T) {
	const publicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKeyMaterialHere user@example"
	var posts, lists int
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			posts++
			// src/modules/ssh/routes.ts: isUniqueViolation -> 409.
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"errors":[{"code":"conflict","detail":"SSH key already exists"}]}`)
		case http.MethodGet:
			lists++
			fmt.Fprintf(w, `{"data":[{"id":"key-existing","name":"build","publicKey":%q,"fingerprint":"SHA256:abc"}]}`, publicKey)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	})
	key, adopted, err := c.CreateSSHKey(t.Context(), "build", publicKey)
	if err != nil {
		t.Fatalf("create after conflict: %v", err)
	}
	if !adopted {
		t.Fatal("adoption was not reported to the caller")
	}
	if key.ID != "key-existing" || key.Fingerprint != "SHA256:abc" {
		t.Fatalf("did not adopt the existing key: %+v", key)
	}
	if posts != 1 || lists != 1 {
		t.Fatalf("posts = %d, lists = %d", posts, lists)
	}
}

// TestCreateSSHKeyKeepsConflictWhenNothingMatches pins that adoption never
// invents a key: an unmatched 409 is still an error.
func TestCreateSSHKeyKeepsConflictWhenNothingMatches(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"errors":[{"code":"conflict","detail":"SSH key already exists"}]}`)
	})
	if _, _, err := c.CreateSSHKey(t.Context(), "build", "ssh-ed25519 AAAAC3NzaOther user@example"); err == nil ||
		!strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected the original conflict, got %v", err)
	}
}

// TestSetByokServerLabelsRejectsAnotherBody pins TF-9/M13: a response that does
// not echo the labels we set is not a successful label update.
func TestSetByokServerLabelsRejectsAnotherBody(t *testing.T) {
	const id = "ssssssss-1111-1111-1111-111111111115"
	c := signedByokTestClient(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		// serverMetadata shape from src/modules/byok/routes.ts.
		fmt.Fprintf(w, `{"data":{"id":%q,"credentialId":"cred","hostname":"host","region":"fsn1","planId":"cx22","imageId":"ubuntu-24.04","phase":"running","action":"","operationId":"op","createdAt":1700000000000,"labels":{"env":"someone-else"},"instance":null}}`, id)
	})
	if _, err := c.SetByokServerLabels(t.Context(), id, map[string]string{"env": "prod"}); err == nil {
		t.Fatal("a label response that does not echo the update was accepted")
	} else if !strings.Contains(err.Error(), "unexpected BYOC server after setting labels") {
		t.Fatalf("error=%v", err)
	}
}

// TestSensitiveCreateKeepsIdempotencyReason pins that the fixed control-plane
// 409 text survives the redaction applied to password-bearing requests, while
// other details stay redacted.
func TestSensitiveCreateKeepsIdempotencyReason(t *testing.T) {
	const password = "abcdefghijklmnopqrstuvwx"
	for _, tt := range []struct {
		name, detail, want, reject string
	}{
		{
			name:   "idempotency mismatch",
			detail: "Idempotency key is already used with a different request payload",
			want:   "different request payload",
			reject: "credential information",
		},
		{
			name:   "other conflict",
			detail: "password " + password + " is rejected",
			want:   "API rejected the request containing credential information",
			reject: password,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := signedByokTestClient(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				fmt.Fprintf(w, `{"errors":[{"code":"conflict","detail":%q}]}`, tt.detail)
			})
			_, err := c.CreateByokLease(t.Context(), ByokLeaseSpec{
				CredentialID: "relay", PlanID: "cx23", Region: "fsn1", ImageID: "ubuntu-24.04",
				TTLSeconds: 900, ByokAccess: ByokAccess{Password: password},
			}, WriteKey("create-byok-lease", "token"))
			if err == nil {
				t.Fatal("a 409 was reported as success")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("missing %q in %q", tt.want, err.Error())
			}
			if strings.Contains(err.Error(), tt.reject) {
				t.Fatalf("leaked %q in %q", tt.reject, err.Error())
			}
		})
	}
}
