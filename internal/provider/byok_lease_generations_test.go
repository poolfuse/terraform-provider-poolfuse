package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

const generationLeaseAddress = "monovps_byok_lease.test"

type generationLease struct {
	ID        string
	State     string
	CreatedAt time.Time
	Confirmed bool
}

type generationFake struct {
	t  *testing.T
	mu sync.Mutex

	now     time.Time
	leases  map[string]*generationLease
	byKey   map[string]string
	created int
	posts   map[string]int
	deleted int

	seed           *generationLease
	seeded         bool
	loseAtCreate   int
	lostFor        int
	loss           map[string]int
	failNewLease   string
	newLeaseSkew   time.Duration
	serverDateSeen int
	// Lease GETs numbered getFailFrom..getFailTo inclusive answer 500, to model
	// a readiness poll that fails after the POST already created the lease.
	leaseGets   int
	getFailFrom int
	getFailTo   int
	// acceptState overrides the state in the create response only, modelling a
	// sparse "provisioning" accept body for an operation that later fails.
	acceptState string
	// serverID is recorded as serverId on every lease, so a failed lease still
	// names the provider server that may bill.
	serverID string
	// deleteRefuses answers DELETE with the lease unchanged, modelling the API
	// refusing to confirm absence for a failed lease with a provider server.
	deleteRefuses bool
}

func newGenerationFake(t *testing.T) *generationFake {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	return &generationFake{
		t: t, now: now, leases: map[string]*generationLease{}, byKey: map[string]string{},
		posts: map[string]int{}, loss: map[string]int{},
	}
}

func (f *generationFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Date", f.now.Format(http.TimeFormat))
	if r.URL.Path != "/v1/public/catalog/providers" &&
		(r.Header.Get("X-Tenant-Id") != "fake-key" || r.Header.Get("X-Signature") == "") {
		f.t.Errorf("unsigned request %s %s", r.Method, r.URL)
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/public/catalog/providers":
		// The provider's clock probe. Advance server time so the next apply is later than
		// leases created by the previous one.
		f.serverDateSeen++
		f.now = f.now.Add(10 * time.Second)
		w.Header().Set("Date", f.now.Format(http.TimeFormat))
		f.write(w, http.StatusOK, map[string]any{"data": []any{}})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/byok/leases":
		key := r.Header.Get("Idempotency-Key")
		f.posts[key]++
		if id, ok := f.byKey[key]; ok {
			if f.loss[id] > 0 {
				f.loss[id]--
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			f.writeLease(w, http.StatusAccepted, f.leases[id])
			return
		}
		if f.seed != nil && !f.seeded {
			f.seeded = true
			f.byKey[key] = f.seed.ID
			f.leases[f.seed.ID] = f.seed
			f.writeLease(w, http.StatusAccepted, f.seed)
			return
		}
		f.created++
		lease := &generationLease{
			ID:        fmt.Sprintf("l%031x", f.created),
			State:     "running",
			CreatedAt: f.now.Add(f.newLeaseSkew),
		}
		if f.failNewLease != "" {
			lease.State = f.failNewLease
		}
		f.byKey[key] = lease.ID
		f.leases[lease.ID] = lease
		accepted := *lease
		if f.acceptState != "" {
			accepted.State = f.acceptState
		}
		if f.created == f.loseAtCreate && f.lostFor > 0 {
			// The API accepted the lease but the response is lost. Replays of the same key
			// keep returning an error until the lease is discovered by the next apply.
			f.loss[lease.ID] = f.lostFor - 1
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		f.writeLease(w, http.StatusAccepted, &accepted)
	case r.Method == http.MethodGet && len(r.URL.Path) > len("/v1/byok/leases/"):
		f.leaseGets++
		if f.getFailFrom > 0 && f.leaseGets >= f.getFailFrom && f.leaseGets <= f.getFailTo {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		id := r.URL.Path[len("/v1/byok/leases/"):]
		lease := f.leases[id]
		if lease == nil {
			http.NotFound(w, r)
			return
		}
		f.writeLease(w, http.StatusOK, lease)
	case r.Method == http.MethodDelete && len(r.URL.Path) > len("/v1/byok/leases/"):
		id := r.URL.Path[len("/v1/byok/leases/"):]
		lease := f.leases[id]
		if lease == nil {
			http.NotFound(w, r)
			return
		}
		if f.deleteRefuses {
			f.writeLease(w, http.StatusOK, lease)
			return
		}
		lease.State = "deleted"
		lease.Confirmed = true
		f.deleted++
		f.writeLease(w, http.StatusOK, lease)
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}
}

func (f *generationFake) writeLease(w http.ResponseWriter, status int, lease *generationLease) {
	var serverID any
	if f.serverID != "" {
		serverID = f.serverID
	}
	body := map[string]any{
		"lease": map[string]any{
			"id": lease.ID, "state": lease.State, "provider": "hetzner",
			"credentialId": byokRelayID, "planId": "cx23", "region": "fsn1", "imageId": "ubuntu-24.04",
			"credentialMode": "password", "labels": map[string]string{},
			"serverId": serverID, "ipv4": "192.0.2.2", "ipv6": nil, "keyId": "fake-key",
			"createdAt":         lease.CreatedAt.Format(time.RFC3339Nano),
			"expiresAt":         lease.CreatedAt.Add(time.Hour).Format(time.RFC3339Nano),
			"deleteRequestedAt": nil, "deletedAt": nil, "absenceConfirmed": lease.Confirmed,
			"reserve": map[string]any{
				"currency": "USD", "hourlyUsd": "0.0120", "reservedUsd": "0.0120",
				"maxUsd": "0.120", "consumedUsd": nil,
			},
			"lastError": nil,
		},
	}
	f.write(w, status, body)
}

func (f *generationFake) write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		f.t.Error(err)
	}
}

func (f *generationFake) expireAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, lease := range f.leases {
		lease.State = "deleted"
		lease.Confirmed = true
	}
}

func generationConfig() string {
	return testHeader + `
resource "monovps_byok_lease" "test" {
  creation_token = "lease-token-1"
  credential_id  = "` + byokRelayID + `"
  hostname       = "lease-generation"
  region         = "fsn1"
  plan_id        = "cx23"
  image_id       = "ubuntu-24.04"
  password       = "abcdefghijklmnopqrstuvwx"
  ttl_seconds    = 900
  max_usd        = "0.120"
}
`
}

func startGenerationAPI(t *testing.T) *generationFake {
	t.Helper()
	f := newGenerationFake(t)
	configureFakeAPI(t, f)
	return f
}

func TestAccByokLeaseExpiryRecreates(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := startGenerationAPI(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{
				Config: generationConfig(),
				Check:  resource.TestCheckResourceAttr(generationLeaseAddress, "id", "l0000000000000000000000000000001"),
			},
			{
				PreConfig: f.expireAll,
				Config:    generationConfig(),
				Check:     resource.TestCheckResourceAttr(generationLeaseAddress, "id", "l0000000000000000000000000000002"),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.created != 2 {
				return fmt.Errorf("expiry created %d leases", f.created)
			}
			return nil
		},
	})
}

func TestAccByokLeaseDestroyRecreates(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := startGenerationAPI(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{
				Config: generationConfig(),
				Check:  resource.TestCheckResourceAttr(generationLeaseAddress, "id", "l0000000000000000000000000000001"),
			},
			{Config: generationConfig(), Destroy: true},
			{
				Config: generationConfig(),
				Check:  resource.TestCheckResourceAttr(generationLeaseAddress, "id", "l0000000000000000000000000000002"),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.created != 2 || f.deleted != 2 {
				return fmt.Errorf("destroy/recreate created %d and deleted %d leases", f.created, f.deleted)
			}
			return nil
		},
	})
}

func TestAccByokLeaseUnknownOutcomeResumesGeneration(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := startGenerationAPI(t)
	f.seed = &generationLease{ID: "l0000000000000000000000000000000", State: "deleted", Confirmed: true, CreatedAt: f.now.Add(-time.Hour)}
	f.loseAtCreate, f.lostFor = 1, 3
	config := generationConfig()
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{Config: config, ExpectError: regexp.MustCompile("outcome unknown for idempotency key")},
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr(generationLeaseAddress, "id", "l0000000000000000000000000000001"),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.created != 1 {
				return fmt.Errorf("unknown outcome created %d leases", f.created)
			}
			if len(f.byKey) != 2 {
				return fmt.Errorf("used %d generations: %v", len(f.byKey), f.posts)
			}
			return nil
		},
	})
}

func TestAccByokLeaseNewFailureStopsAtOneGeneration(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := startGenerationAPI(t)
	f.seed = &generationLease{ID: "l0000000000000000000000000000000", State: "deleted", Confirmed: true, CreatedAt: f.now.Add(-time.Hour)}
	f.failNewLease = "failed"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{
				Config:      generationConfig(),
				ExpectError: regexp.MustCompile("failed during this apply"),
			},
		},
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.created != 1 || len(f.byKey) != 2 {
		t.Fatalf("a new failed lease looped: created=%d generations=%d", f.created, len(f.byKey))
	}
	for key, id := range f.byKey {
		if id != f.seed.ID && f.posts[key] != 1 {
			t.Fatalf("a new failed lease was retried %d times", f.posts[key])
		}
	}
}

func TestAccByokLeaseSameSecondFailureStops(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := startGenerationAPI(t)
	f.seed = &generationLease{ID: "l0000000000000000000000000000000", State: "deleted", Confirmed: true, CreatedAt: f.now.Add(-time.Hour)}
	f.failNewLease = "failed"
	// A new lease created just before the whole-second Date header is still this walk's lease.
	f.newLeaseSkew = -500 * time.Millisecond
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{
				Config:      generationConfig(),
				ExpectError: regexp.MustCompile("failed during this apply"),
			},
		},
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.created != 1 || len(f.byKey) != 2 {
		t.Fatalf("same-second failure looped: created=%d generations=%d", f.created, len(f.byKey))
	}
	for key, id := range f.byKey {
		if id != f.seed.ID && f.posts[key] != 1 {
			t.Fatalf("same-second failure was retried %d times", f.posts[key])
		}
	}
}

func TestAccByokLeaseNeedsAttentionStops(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := startGenerationAPI(t)
	f.seed = &generationLease{ID: "l0000000000000000000000000000000", State: "needs_attention", CreatedAt: f.now.Add(-time.Hour)}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{
				Config:      generationConfig(),
				ExpectError: regexp.MustCompile(`(?s)lease l[0-9a-f]+ is halted with needs_attention.*will not clear by retrying.*provider account.*support`),
			},
		},
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.created != 0 || len(f.byKey) != 1 {
		t.Fatalf("needs_attention was retried: created=%d generations=%d", f.created, len(f.byKey))
	}
	for key := range f.byKey {
		if f.posts[key] != 1 {
			t.Fatalf("needs_attention was retried %d times", f.posts[key])
		}
	}
}

func TestAccByokLeaseGeneratesCreationToken(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	startGenerationAPI(t)
	config := testHeader + `
resource "monovps_byok_lease" "test" {
  credential_id  = "` + byokRelayID + `"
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
			{
				Config: config,
				Check:  resource.TestMatchResourceAttr(generationLeaseAddress, "creation_token", byokCreationTokenPattern),
			},
			{
				// The generated token is in state, so a replan never creates again.
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

func TestAccByokServerGeneratesCreationToken(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	configureFakeAPI(t, f)
	config := testHeader + `
resource "monovps_byok_server" "test" {
  credential_id   = "` + byokRelayID + `"
  hostname        = "server-without-token"
  region          = "fsn1"
  plan_id         = "cx23"
  image_id        = "ubuntu-24.04"
  ssh_public_keys = ["ssh-ed25519 sample-fake-key"]
  labels          = { env = "test" }
  volume_ids      = ["dddddddd-1111-1111-1111-111111111111"]
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  resource.TestMatchResourceAttr(byokServerAddress, "creation_token", byokCreationTokenPattern),
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.serverCreates != 1 {
				return fmt.Errorf("token-less config created %d servers", f.serverCreates)
			}
			return nil
		},
	})
}
