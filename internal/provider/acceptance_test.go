package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

const serverAddress = "monovps_server.test"
const testHeader = `
terraform {
  required_providers {
    monovps = { source = "registry.terraform.io/monovps/monovps" }
  }
}
provider "monovps" {}
`

func TestAccProviderLifecycle(t *testing.T) {
	f := startFakeAPI(t)
	const keyAddress = "monovps_ssh_key.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{
				Config: lifecycleConfig("small", "first"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectKnownValue(serverAddress, tfjsonpath.New("quoted_hourly_price_micros"), knownvalue.Int64Exact(12000)),
					plancheck.ExpectKnownValue(serverAddress, tfjsonpath.New("quoted_monthly_compute_micros"), knownvalue.Int64Exact(8000000)),
				}},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(serverAddress, "id", "server-1"),
					resource.TestCheckResourceAttr(serverAddress, "status", "running"),
					resource.TestCheckResourceAttr(serverAddress, "ipv4", "192.0.2.10"),
					resource.TestCheckResourceAttr(serverAddress, "ipv6", "2001:db8::10"),
					resource.TestCheckResourceAttr(serverAddress, "labels.env", "first"),
					resource.TestCheckResourceAttr(serverAddress, "ssh_key_ids.0", "key-1"),
					resource.TestCheckResourceAttr(serverAddress, "quoted_currency", "USD"),
					resource.TestCheckResourceAttrSet(serverAddress, "quoted_traffic_terms_json"),
					resource.TestCheckResourceAttr(keyAddress, "fingerprint", "SHA256:fake"),
					resource.TestCheckResourceAttr("data.monovps_server.test", "id", "server-1"),
					resource.TestCheckResourceAttr("data.monovps_plans.test", "plans.0.locations.0.image_codes.0", "ubuntu:24.04"),
					resource.TestCheckResourceAttr("data.monovps_locations.test", "locations.0.country_code", "US"),
					resource.TestCheckResourceAttr("data.monovps_images.test", "images.#", "2"),
					resource.TestCheckResourceAttr("data.monovps_images.test", "images.1.canonical_code", "debian:12"),
				),
			},
			{
				Config: lifecycleConfig("small", "second"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serverAddress, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(serverAddress, "id", "server-1"),
					resource.TestCheckResourceAttr(serverAddress, "labels.env", "second"),
				),
			},
			{
				Config: lifecycleConfig("medium", "second"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serverAddress, plancheck.ResourceActionReplace),
				}},
				Check: resource.TestCheckResourceAttr(serverAddress, "id", "server-2"),
			},
			{
				ResourceName: serverAddress, ImportState: true, ImportStateVerify: true,
				Check: resource.TestCheckNoResourceAttr(serverAddress, "creation_token"),
				ImportStateVerifyIgnore: []string{
					"accept_quote", "creation_token", "quote_fingerprint", "quoted_hourly_price_micros", "quoted_monthly_compute_micros",
					"quoted_currency", "quoted_traffic_terms_json", "quoted_traffic_hold_micros",
					"quoted_minimum_billed_hours", "quoted_minimum_charge_micros", "quoted_terms_version",
					"quoted_terms_digest", "quoted_terms_url", "quoted_provider_aup_url",
				},
			},
			{ResourceName: keyAddress, ImportState: true, ImportStateVerify: true,
				// adopted is a creation-time fact the read API cannot return.
				ImportStateVerifyIgnore: []string{"adopted"}},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.created != 2 || f.createCalls != 3 || f.labelCalls != 3 || f.sshKey != nil || !f.cleanupRead {
				return fmt.Errorf("unexpected lifecycle totals, created=%d create calls=%d label calls=%d SSH cleanup=%t",
					f.created, f.createCalls, f.labelCalls, f.cleanupRead)
			}
			for id, s := range f.servers {
				if s.tombstoneReads < 2 {
					return fmt.Errorf("server %s was released without checking provider confirmation", id)
				}
			}
			return nil
		},
	})
}

func TestAccQuoteApproval(t *testing.T) {
	f := startFakeAPI(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{Config: serverConfig("small", false, "", "{}", `["key-1"]`), ExpectError: regexp.MustCompile("Quote approval required")},
			{
				Config:      serverConfig("small", true, strings.Repeat("a", 64), "{}", `["key-1"]`),
				ExpectError: regexp.MustCompile("Commercial quote changed"),
			},
			{
				Config: serverConfig("small", true, "", "{}", `["key-1"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectKnownValue(serverAddress, tfjsonpath.New("quoted_hourly_price_micros"), knownvalue.Int64Exact(12000)),
					planCheckFunc(func() {
						f.mu.Lock()
						defer f.mu.Unlock()
						f.price = 13000
					}),
				}},
				// Core may expand the plan before Create sees its planned quote.
				ExpectError: regexp.MustCompile("Commercial quote changed|Provider produced inconsistent final plan"),
			},
		},
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createCalls != 0 {
		t.Errorf("sent %d provision requests without current approval", f.createCalls)
	}
}

func TestAccResumeProvision(t *testing.T) {
	f := startFakeAPI(t)
	f.mu.Lock()
	f.loseReceipts = 3
	f.mu.Unlock()
	config := serverConfig("small", true, "", "{}", `["key-1"]`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{Config: config, ExpectError: regexp.MustCompile("outcome unknown for idempotency key")},
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr(serverAddress, "id", "server-1"),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.created != 1 || f.createCalls != 4 {
				return fmt.Errorf("resume created %d servers across %d provision calls", f.created, f.createCalls)
			}
			return nil
		},
	})
}

type planCheckFunc func()

func (f planCheckFunc) CheckPlan(_ context.Context, _ plancheck.CheckPlanRequest, _ *plancheck.CheckPlanResponse) {
	f()
}

func lifecycleConfig(plan, label string) string {
	return serverConfig(plan, true, "", fmt.Sprintf("{ env = %q }", label), "[monovps_ssh_key.test.id]") + `
resource "monovps_ssh_key" "test" {
  name       = "test"
  public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAPVvGL0zqJO3MKKrSStzWOCL9tgKUYIVrXUZmhXQ2MA test"
}
data "monovps_plans" "test" {
  provider_key  = "upstream"
  location      = "global:US:city"
  min_cpu       = 1
  min_memory_mb = 512
}
data "monovps_locations" "test" {
  country_code = "US"
}
data "monovps_images" "test" {
  provider_key = "upstream"
  type         = "os"
}
data "monovps_server" "test" {
  id = monovps_server.test.id
}
`
}

func serverConfig(plan string, accept bool, pin, labels, sshKeyIDs string) string {
	return testHeader + fmt.Sprintf(`
resource "monovps_server" "test" {
  provider_key              = "upstream"
  plan                      = %q
  location                  = "global:US:city"
  image                     = "ubuntu:24.04"
  hostname                  = "test-server"
  creation_token            = "6424e436-5c0d-4c65-840f-40388e78c572"
  accept_quote              = %t
  expected_quote_fingerprint = %s
  labels                    = %s
  ssh_key_ids               = %s
}
`, plan, accept, hclNullable(pin), labels, sshKeyIDs)
}

func hclNullable(value string) string {
	if value == "" {
		return "null"
	}
	return fmt.Sprintf("%q", value)
}

func testFactories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"monovps": providerserver.NewProtocol6WithError(New("test")()),
	}
}

type fakeServer struct {
	body           string
	id             string
	spec           client.ServerSpec
	version        int64
	labels         map[string]string
	readinessReads int
	deleted        bool
	tombstoneReads int
}

type fakeAPI struct {
	t            *testing.T
	mu           sync.Mutex
	price        int64
	created      int
	createCalls  int
	loseReceipts int
	labelCalls   int
	servers      map[string]*fakeServer
	byKey        map[string]*fakeServer
	sshKey       *client.SSHKey
	cleanupRead  bool
	// read404 and delete404 make GET and DELETE /v1/resources/:id answer with
	// the given 404 shape (html, route or typed) so a refresh or destroy cannot
	// prove absence.
	read404   string
	delete404 string
}

func startFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeAPI{
		t: t, price: 12000, loseReceipts: 1,
		servers: make(map[string]*fakeServer), byKey: make(map[string]*fakeServer),
	}
	configureFakeAPI(t, http.HandlerFunc(f.serve))
	return f
}

func configureFakeAPI(t *testing.T, handler http.Handler) {
	t.Helper()
	httpServer := httptest.NewServer(handler)
	t.Cleanup(httpServer.Close)
	t.Setenv("MONOVPS_API_URL", httpServer.URL)
	t.Setenv("MONOVPS_API_KEY_ID", "fake-key")
	t.Setenv("MONOVPS_API_SECRET", "fake-secret")
	t.Setenv(resource.EnvTfAccProviderNamespace, "monovps")
	t.Setenv(resource.EnvTfAccProviderHost, "registry.terraform.io")
	t.Setenv("CHECKPOINT_DISABLE", "1")
	mirror := t.TempDir()
	cliConfig := filepath.Join(t.TempDir(), "cli.rc")
	if err := os.WriteFile(cliConfig, []byte(fmt.Sprintf(`
provider_installation {
  filesystem_mirror {
    path = %q
  }
}
`, mirror)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TF_CLI_CONFIG_FILE", cliConfig)
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("X-Tenant-Id") != "fake-key" || len(r.Header.Get("X-Signature")) != 64 || r.Header.Get("X-Timestamp") == "" {
		f.t.Errorf("unsigned request %s %s", r.Method, r.URL)
	}
	switch r.Method {
	case http.MethodPost, http.MethodDelete:
		id, err := uuid.Parse(r.Header.Get("Idempotency-Key"))
		if err != nil || id.Version() != 4 || id.Variant() != uuid.RFC4122 {
			f.t.Errorf("wrong idempotency key on %s %s", r.Method, r.URL)
		}
	}
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, "/v1/catalog/"):
		f.catalog(w, r)
	case path == "/v1/resources/commercial-quote" && r.Method == http.MethodPost:
		f.quote(w, r)
	case path == "/v1/resources" && r.Method == http.MethodPost:
		f.provision(w, r)
	case strings.HasPrefix(path, "/v1/resources/"):
		f.server(w, r)
	case strings.HasPrefix(path, "/v1/ssh-keys") || strings.HasPrefix(path, "/v1/ssh-key-cleanups"):
		f.ssh(w, r)
	default:
		f.t.Errorf("unexpected API request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}
}

func (f *fakeAPI) catalog(w http.ResponseWriter, r *http.Request) {
	q, path := r.URL.Query(), r.URL.Path
	switch path {
	case "/v1/catalog/images":
		if q.Get("provider") != "" && (q.Get("provider") != "upstream" || q.Get("type") != "os") {
			f.t.Errorf("wrong image filters %s", q)
		}
		if q.Get("cursor") != "" {
			fmt.Fprint(w, `{"data":[{"canonicalCode":"debian:12","type":"os","name":"Debian","distribution":"debian","version":"12","architecture":"amd64","appName":null,"providerCount":1}],"meta":{"nextCursor":null}}`)
			return
		}
		fmt.Fprint(w, `{"data":[{"canonicalCode":"ubuntu:24.04","type":"os","name":"Ubuntu","distribution":"ubuntu","version":"24.04","architecture":"amd64","appName":null,"providerCount":2}],"meta":{"nextCursor":1}}`)
	case "/v1/catalog/locations":
		if q.Get("countryCode") != "US" {
			f.t.Errorf("wrong location filter %s", q)
		}
		fmt.Fprint(w, `{"data":[{"canonicalCode":"global:US:city","name":"City","zone":null,"countryCode":"US","city":"City","latitude":null,"longitude":null,"providerCount":1}],"meta":{"nextCursor":null}}`)
	case "/v1/catalog/plans":
		if q.Get("provider") != "upstream" || q.Get("canonicalCode") != "global:US:city" ||
			q.Get("min_cpu") != "1" || q.Get("min_memory_mb") != "512" {
			f.t.Errorf("wrong plan filters %s", q)
		}
		fmt.Fprint(w, `{"data":[{"planId":"small","providerKey":"upstream","name":"Small","cpuCores":1,"memoryMb":1024,"storageGb":25,"currency":"USD","locations":[{"canonicalCode":"global:US:city","locationId":"native-city","available":true,"canonicalImageCodes":["ubuntu:24.04"]}]}],"meta":{"nextCursor":null}}`)
	default:
		f.t.Errorf("unexpected catalog path %s", path)
		http.NotFound(w, r)
	}
}

func (f *fakeAPI) quote(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string
		client.Placement
	}
	decodeRequest(f.t, r.Body, &req)
	if req.Action != "create" || req.Image != "ubuntu:24.04" || req.Location != "global:US:city" {
		f.t.Errorf("wrong quote placement %+v", req)
	}
	digest := strings.Repeat("a", 64)
	data := map[string]any{
		"action": "create", "resourceId": nil, "providerKey": req.Provider, "planProviderId": req.Plan,
		"canonicalImageCode": req.Image, "canonicalLocationCode": req.Location, "unitPriceMicros": f.price,
		"unitPriceMinor": 1.2, "currency": "USD", "effectiveFrom": 1, "effectiveTo": nil,
		"quotedAt": f.price + int64(f.createCalls), "billingUnit": "active_hour",
		"terms":       map[string]any{"version": "2026-01", "digest": digest, "url": "https://example.invalid/terms"},
		"providerAup": map[string]any{"provider": req.Provider, "url": "https://example.invalid/aup"},
		"traffic": map[string]any{
			"includedBytes": "1000000000", "proration": "hourly", "policyOptions": []string{"pay"},
			"overage": map[string]any{"customerMicros": "2000", "unitBytes": "1000000"},
		},
		"trafficHoldMicros": 50000, "trafficOveragePolicy": "pay", "minimumBilledHours": 2, "minimumChargeMicros": 24000,
		"billabilityPolicy": map[string]any{"id": "policy", "digest": digest, "payload": map[string]any{}},
		"commercialAcceptance": map[string]any{
			"accepted": true, "providerAupDigest": digest, "termsVersionId": "2026-01", "termsDigest": digest,
			"billabilityPolicyId": "policy", "billabilityPolicyDigest": digest, "trafficOveragePolicy": "pay",
			"monthlyCapMicros": 8000000, "monthlyCapRule": "utc_calendar_month_v1",
		},
		"monthlyCapMicros": 8000000, "monthlyCapRule": "utc_calendar_month_v1",
	}
	writeData(w, http.StatusOK, data)
}

func (f *fakeAPI) provision(w http.ResponseWriter, r *http.Request) {
	f.createCalls++
	body, _ := io.ReadAll(r.Body)
	key := r.Header.Get("Idempotency-Key")
	if existing := f.byKey[key]; existing != nil {
		if existing.body != string(body) {
			f.t.Error("changed body on same-key provision replay")
		}
		if f.createCalls <= f.loseReceipts {
			w.WriteHeader(http.StatusServiceUnavailable)
		} else {
			f.receipt(w, existing.id, "provision")
		}
		return
	}
	var req struct {
		Kind                 string
		Spec                 client.ServerSpec
		Terms                client.Terms
		CommercialAcceptance struct {
			Accepted    bool
			TermsDigest string
		}
	}
	decodeRequest(f.t, strings.NewReader(string(body)), &req)
	if req.Kind != "compute.instance" || req.Spec.Hostname != "test-server" || !req.CommercialAcceptance.Accepted ||
		req.Terms.Version != "2026-01" || req.Terms.Digest != req.CommercialAcceptance.TermsDigest {
		f.t.Errorf("invalid create body %s", body)
	}
	if f.sshKey != nil && !slices.Equal(req.Spec.SSHKeyIDs, []string{f.sshKey.ID}) {
		f.t.Errorf("wrong SSH keys in create request %+v", req.Spec.SSHKeyIDs)
	}
	f.created++
	id := fmt.Sprintf("server-%d", f.created)
	row := &fakeServer{id: id, spec: req.Spec, body: string(body), version: 1, labels: map[string]string{}}
	f.servers[id] = row
	f.byKey[key] = row
	if f.createCalls <= f.loseReceipts {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	f.receipt(w, id, "provision")
}

func (f *fakeAPI) server(w http.ResponseWriter, r *http.Request) {
	if f.read404 != "" && r.Method == http.MethodGet {
		write404Kind(w, f.read404)
		return
	}
	if f.delete404 != "" && r.Method == http.MethodDelete {
		write404Kind(w, f.delete404)
		return
	}
	id := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/resources/"), "/")[0]
	row := f.servers[id]
	if row == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodDelete {
		row.deleted = true
		f.receipt(w, id, "terminate")
		return
	}
	if row.deleted {
		if r.URL.Query().Get("includeDeleted") != "true" {
			http.NotFound(w, r)
			return
		}
		row.tombstoneReads++
		data := map[string]any{"id": id, "phase": "terminated", "deletionAcceptedAt": 1, "providerConfirmedAt": nil}
		if row.tombstoneReads >= 2 {
			data["providerConfirmedAt"] = 2
		}
		writeData(w, http.StatusOK, data)
		return
	}
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/labels") {
		var req struct {
			Labels  map[string]string
			Version int64
		}
		decodeRequest(f.t, r.Body, &req)
		if req.Version != row.version {
			f.t.Error("label update omitted the current server version")
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.labelCalls++
		row.version++
		row.labels = req.Labels
	}
	row.readinessReads++
	status := client.Status{Phase: "provisioning"}
	if row.readinessReads > 1 {
		status = client.Status{
			Phase: "running", PowerState: "running",
			IPs: []client.IP{{Address: "192.0.2.10", Version: 4, IsPrimary: true}, {Address: "2001:db8::10", Version: 6}},
		}
	}
	writeData(w, http.StatusOK, map[string]any{
		"id": id, "kind": "compute.instance", "spec": row.spec, "status": status, "version": row.version, "labels": row.labels,
	})
}

func (f *fakeAPI) receipt(w http.ResponseWriter, id, action string) {
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "accepted", "resourceId": id, "action": action, "taskId": action + ":" + id, "expectedVersion": 1,
	})
}

func (f *fakeAPI) ssh(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/ssh-keys":
		row := client.SSHKey{}
		decodeRequest(f.t, r.Body, &row)
		row.ID, row.Fingerprint = "key-1", "SHA256:fake"
		f.sshKey = &row
		writeData(w, http.StatusCreated, row)
	case r.Method == http.MethodGet && r.URL.Path == "/v1/ssh-keys":
		keys := []client.SSHKey{}
		if f.sshKey != nil {
			keys = append(keys, *f.sshKey)
		}
		writeData(w, http.StatusOK, keys)
	case r.Method == http.MethodDelete && r.URL.Path == "/v1/ssh-keys/key-1":
		f.sshKey = nil
		writeData(w, http.StatusAccepted, map[string]any{"id": "key-1", "cleanupId": "cleanup-1", "state": "pending"})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/ssh-key-cleanups/cleanup-1":
		f.cleanupRead = true
		writeData(w, http.StatusOK, map[string]any{"id": "cleanup-1", "sshKeyId": "key-1", "state": "terminal_succeeded"})
	default:
		f.t.Errorf("unexpected SSH API request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}
}

func decodeRequest(t *testing.T, body io.Reader, dst any) {
	t.Helper()
	if err := json.NewDecoder(body).Decode(dst); err != nil {
		t.Errorf("invalid request body: %v", err)
	}
}

func writeData(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func TestAccServerGeneratesCreationToken(t *testing.T) {
	startFakeAPI(t)
	config := testHeader + `
resource "monovps_server" "test" {
  provider_key = "upstream"
  plan         = "small"
  location     = "global:US:city"
  image        = "ubuntu:24.04"
  hostname     = "test-server"
  accept_quote = true
  ssh_key_ids  = ["key-1"]
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  resource.TestMatchResourceAttr(serverAddress, "creation_token", regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)),
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}
