package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

// notFoundEnvelope is the MonoVPS resource-not-found body (src/errors.ts
// notFound) with the JSON content type the API sets.
func notFoundEnvelope(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	fmt.Fprint(w, `{"errors":[{"code":"not_found","detail":"Not found"}]}`)
}

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	c, err := New(s.URL, "id", "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	c.pollInterval = time.Millisecond
	return c
}

func TestAPIErrorMapping(t *testing.T) {
	for _, tt := range []struct {
		name, body, code string
		status           int
		unknown          bool
	}{
		{"scope", `{"errors":[{"code":"scope_denied","detail":"denied test-secret"}],"meta":{"correlationId":"trace-1"}}`, "scope_denied", 403, false},
		{"wallet", `{"error":{"code":"wallet_balance_insufficient","message":"funds required"}}`, "wallet_balance_insufficient", 402, false},
		{"quota", `{"errors":[{"code":"quota_exceeded","detail":"quota reached"}]}`, "quota_exceeded", 429, false},
		{"settlement", `{"errors":[{"code":"traffic_settlement_confirmation_required","detail":"approval needed"}],"meta":{"settlementMicros":123}}`, "traffic_settlement_confirmation_required", 409, false},
		{"in progress", `{"errors":[{"code":"request_in_progress","detail":"in flight"}]}`, "request_in_progress", 409, true},
		{"redirect", "", "redirect_refused", 307, false},
		{"invalid error body", "not json", "api_error", 503, true},
		{"unexpected success body", "not json", "invalid_response", 202, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "1.5")
				w.Header().Set("Location", "/redirects-are-refused")
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			})
			_, _, err := fetch[SSHKey](t.Context(), c, true, http.MethodPost, "/v1/ssh-keys", nil, nil, uuid.NewString())
			var api *APIError
			if !errors.As(err, &api) || api.Code != tt.code || api.Status != tt.status || api.Ambiguous != tt.unknown {
				t.Fatalf("unexpected error: %+v", err)
			}
			if strings.Contains(err.Error(), "test-secret") {
				t.Fatal("diagnostic contains secret")
			}
			if tt.name == "scope" && (api.CorrelationID != "trace-1" || api.RetryAfter != 1500*time.Millisecond) {
				t.Fatalf("missing error details: %+v", api)
			}
			if tt.name == "settlement" && (api.Settlement == nil || *api.Settlement != 123) {
				t.Fatalf("missing settlement amount: %+v", api)
			}
		})
	}
}

func TestCreateServerRecoversUnknownOutcome(t *testing.T) {
	var writes, created, reads atomic.Int32
	var mu sync.Mutex
	var priorBody []byte
	p := Placement{Provider: "upstream", Plan: "small", Location: "global:US:city", Image: "ubuntu"}
	q := Quote{Placement: p, Terms: Terms{Version: "1", Digest: "digest"}, Commercial: json.RawMessage(`{"accepted":true}`)}
	spec := ServerSpec{Placement: p, Hostname: "machine"}
	key := WriteKey("create-server", "generation", spec.Hostname)
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/resources":
			mu.Lock()
			defer mu.Unlock()
			raw, _ := io.ReadAll(r.Body)
			if r.Header.Get("Idempotency-Key") != key {
				t.Error("create changed idempotency key")
			}
			if writes.Add(1) == 1 {
				priorBody = raw
				created.Add(1)
			}
			if string(raw) != string(priorBody) {
				t.Error("create changed replay payload")
			}
			if writes.Load() <= 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, `{"status":"accepted","action":"provision","resourceId":"srv-1","taskId":"provision:srv-1"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/resources/srv-1":
			reads.Add(1)
			fmt.Fprint(w, `{"data":{"id":"srv-1","kind":"compute.instance","status":{"phase":"running","ips":[{"address":"192.0.2.1","version":4,"isPrimary":true}]}}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	parsed, err := uuid.Parse(key)
	if err != nil || parsed.Version() != 4 || parsed.Variant() != uuid.RFC4122 {
		t.Fatalf("invalid create key %s", key)
	}
	if _, err := c.CreateServer(t.Context(), spec, q, key); !outcomeUnknown(err) || !strings.Contains(err.Error(), key) {
		t.Fatalf("expected unknown outcome with a recovery key, got %v", err)
	}
	retryKey := WriteKey("create-server", "generation", spec.Hostname)
	receipt, err := c.CreateServer(t.Context(), spec, q, retryKey)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.WaitReady(t.Context(), receipt.ResourceID)
	if err != nil || got.Address(4) != "192.0.2.1" || created.Load() != 1 || reads.Load() != 1 {
		t.Fatalf("read-back = %+v, err = %v, created = %d, reads = %d", got, err, created.Load(), reads.Load())
	}
}

func TestDeleteServerWaitsForProof(t *testing.T) {
	for _, tt := range []struct {
		name, final, wantError       string
		unknown, pending, settlement bool
	}{
		{name: "accepted then certified", final: `{"id":"srv","phase":"terminated","deletionAcceptedAt":1,"providerConfirmedAt":3}`},
		{name: "unknown receipt then certified", unknown: true, final: `{"id":"srv","phase":"terminated","deletionAcceptedAt":1,"providerConfirmedAt":3}`},
		{name: "resumes pending deletion", pending: true, final: `{"id":"srv","phase":"terminated","deletionAcceptedAt":1,"providerConfirmedAt":3}`},
		{name: "terminal failure", final: `{"id":"srv","phase":"failed","deletionAcceptedAt":1,"providerConfirmedAt":null}`, wantError: "termination reached phase"},
		{name: "status without proof", final: `{"id":"srv","phase":"terminated","deletionAcceptedAt":1,"providerConfirmedAt":null}`, wantError: "deadline exceeded"},
		{name: "settlement requires approval", settlement: true, wantError: "traffic_settlement_confirmation_required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var reads, deletes atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					deletes.Add(1)
					if r.Header.Get("Idempotency-Key") == "" {
						t.Error("missing delete idempotency key")
					}
					switch {
					case tt.unknown:
						w.WriteHeader(http.StatusServiceUnavailable)
					case tt.settlement:
						w.WriteHeader(http.StatusConflict)
						fmt.Fprint(w, `{"errors":[{"code":"traffic_settlement_confirmation_required","detail":"approval needed"}],"meta":{"settlementMicros":50}}`)
					default:
						w.WriteHeader(http.StatusAccepted)
						fmt.Fprint(w, `{"status":"accepted","action":"terminate","resourceId":"srv","taskId":"terminate:srv"}`)
					}
					return
				}
				if got := r.URL.Query().Get("includeDeleted"); got != "true" {
					t.Errorf("includeDeleted = %q", got)
				}
				var data string
				switch n := reads.Add(1); {
				case n == 1 && !tt.pending:
					data = `{"id":"srv","kind":"compute.instance","status":{"phase":"running"}}`
				case n <= 2:
					data = `{"id":"srv","phase":"terminating","deletionAcceptedAt":1,"providerConfirmedAt":null}`
				default:
					data = tt.final
				}
				if data == "" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				fmt.Fprintf(w, `{"data":%s}`, data)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
			defer cancel()
			err := c.DeleteServer(ctx, "srv", nil)
			if tt.wantError == "" && err != nil || tt.wantError != "" && (err == nil || !strings.Contains(err.Error(), tt.wantError)) {
				t.Fatalf("delete error = %v, wanted %q", err, tt.wantError)
			}
			wantDeletes := int32(1)
			if tt.pending {
				wantDeletes = 0
			}
			if deletes.Load() != wantDeletes || (!tt.settlement && reads.Load() < 3) {
				t.Fatalf("delete writes = %d, status reads = %d", deletes.Load(), reads.Load())
			}
		})
	}
}

// TestCreateServerApprovalPendingIsNotUnknown pins that a 202
// key_policy_approval_pending body is a fact, not an ambiguous write: no server
// exists, the operator must approve, and the approval URL must reach the user.
func TestCreateServerApprovalPendingIsNotUnknown(t *testing.T) {
	var posts atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/resources" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusTeapot)
			return
		}
		posts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		// src/modules/key-policy/enforcement.ts (ApiError 202 with errors+meta)
		// and api/openapi.yaml KeyApprovalPending.
		fmt.Fprint(w, `{"errors":[{"code":"key_policy_approval_pending","detail":"Account owner approval is required"}],"meta":{"approvalId":"appr-1","approvalUrl":"https://dash.monovps.com/api-keys?approval=appr-1","correlationId":"trace-1"}}`)
	})
	spec := ServerSpec{Placement: Placement{Provider: "upstream", Plan: "small", Location: "global:US:city", Image: "ubuntu"}, Hostname: "machine"}
	q := Quote{Placement: spec.Placement, Terms: Terms{Version: "1", Digest: "digest"}, Commercial: json.RawMessage(`{"accepted":true}`)}
	_, err := c.CreateServer(t.Context(), spec, q, WriteKey("create-server", "token", spec.Hostname))
	if err == nil {
		t.Fatal("approval-pending create was reported as success")
	}
	var api *APIError
	if !errors.As(err, &api) || api.Code != "key_policy_approval_pending" || api.Status != http.StatusAccepted {
		t.Fatalf("unexpected error: %+v", err)
	}
	if api.Ambiguous || outcomeUnknown(err) {
		t.Fatalf("approval pending was reported as an unknown outcome: %v", err)
	}
	if !strings.Contains(err.Error(), "https://dash.monovps.com/api-keys?approval=appr-1") {
		t.Fatalf("approval URL is missing from the error: %v", err)
	}
	if posts.Load() != 1 {
		t.Fatalf("approval pending was retried %d times", posts.Load())
	}
}

// TestDeleteServerTreatsMissingServerAsDeleted pins that a destroy of a server
// the API no longer has cannot fail: GET /v1/resources/:id returns 404 when the
// row is absent for this tenant, and no DELETE is needed.
func TestDeleteServerTreatsMissingServerAsDeleted(t *testing.T) {
	var deletes, reads atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes.Add(1)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		reads.Add(1)
		// src/modules/resources/routes.ts: getManagedResource miss -> 404
		// not_found envelope.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"errors":[{"code":"not_found","detail":"Resource not found"}]}`)
	})
	if err := c.DeleteServer(t.Context(), "srv-gone", nil); err != nil {
		t.Fatalf("destroy of an absent server failed: %v", err)
	}
	if deletes.Load() != 0 || reads.Load() != 1 {
		t.Fatalf("deletes = %d, reads = %d", deletes.Load(), reads.Load())
	}
}

// TestCreateServerRequiresTaskID pins M18: a 2xx accepted body without a task id
// is not a usable receipt, whatever else it contains.
func TestCreateServerRequiresTaskID(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"status":"accepted","resourceId":"srv-1","action":"provision"}`)
	})
	spec := ServerSpec{Placement: Placement{Provider: "upstream", Plan: "small", Location: "global:US:city", Image: "ubuntu"}, Hostname: "machine"}
	q := Quote{Placement: spec.Placement, Terms: Terms{Version: "1", Digest: "digest"}, Commercial: json.RawMessage(`{"accepted":true}`)}
	_, err := c.CreateServer(t.Context(), spec, q, WriteKey("create-server", "token", spec.Hostname))
	var api *APIError
	if !errors.As(err, &api) || api.Code != "invalid_receipt" {
		t.Fatalf("a receipt without taskId was accepted: %v", err)
	}
}

// TestIsNotFoundRequiresAResourceEnvelope pins the typed-404 rule: a bare 404 is
// not proof of absence. Proxies answer 404 with HTML, and the router answers an
// unknown path with the same not_found code as a missing resource
// (src/entrypoints/http-app.ts), so both must stay errors.
func TestIsNotFoundRequiresAResourceEnvelope(t *testing.T) {
	const resource = `{"errors":[{"code":"not_found","detail":"Resource not found"}]}`
	const route = `{"errors":[{"code":"not_found","detail":"Route not found"}]}`
	for _, tt := range []struct {
		name        string
		status      int
		contentType string
		body        string
		want        bool
	}{
		{"resource miss", http.StatusNotFound, "application/json", resource, true},
		{"json suffix", http.StatusNotFound, "application/problem+json", resource, true},
		{"route miss", http.StatusNotFound, "application/json", route, false},
		{"route code", http.StatusNotFound, "application/json", `{"errors":[{"code":"route_not_found","detail":"no route"}]}`, false},
		{"html page", http.StatusNotFound, "text/html; charset=utf-8", "<html><body>Not Found</body></html>", false},
		{"json body without content type", http.StatusNotFound, "", resource, false},
		{"plain text json body", http.StatusNotFound, "text/plain", resource, false},
		{"empty envelope", http.StatusNotFound, "application/json", `{"errors":[]}`, false},
		{"server error", http.StatusInternalServerError, "application/json", resource, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				if tt.contentType != "" {
					w.Header().Set("Content-Type", tt.contentType)
				}
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			})
			_, _, err := fetch[SSHKey](t.Context(), c, true, http.MethodGet, "/v1/ssh-keys/missing", nil, nil, "")
			if err == nil {
				t.Fatal("a 404 was reported as success")
			}
			if got := IsNotFound(err); got != tt.want {
				t.Fatalf("IsNotFound = %t, want %t (%v)", got, tt.want, err)
			}
			var api *APIError
			if !errors.As(err, &api) || api.Status != tt.status {
				t.Fatalf("unexpected error type: %v", err)
			}
			if tt.want && !api.JSON {
				t.Fatal("a typed not-found did not record the JSON envelope")
			}
		})
	}
}
