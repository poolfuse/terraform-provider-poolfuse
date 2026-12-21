package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

const poolfuseLeaseAddress = "poolfuse_byok_lease.test"

// These are the end-to-end Terraform acceptance tests for poolfuse_byok_lease:
// the real CLI plans and applies against the fake API, so the provider's plan
// and apply answers are checked by Terraform itself instead of by a unit test
// that emulates them.

// poolfuseFactories runs the canonical provider name, the one the docs and the
// Coder templates use. The header and the namespace come from
// poolfuse_brand_test.go.
func poolfuseFactories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"poolfuse": providerserver.NewProtocol6WithError(New("test")()),
	}
}

// configurePoolfuseAPI is configureFakeAPI for the canonical provider name: the
// provider reads POOLFUSE_* first, and the test framework installs the provider
// under the address the configuration names.
func configurePoolfuseAPI(t *testing.T, handler http.Handler) {
	t.Helper()
	httpServer := httptest.NewServer(handler)
	t.Cleanup(httpServer.Close)
	t.Setenv("POOLFUSE_API_URL", httpServer.URL)
	t.Setenv("POOLFUSE_API_KEY_ID", "fake-key")
	t.Setenv("POOLFUSE_API_SECRET", "fake-secret")
	t.Setenv(resource.EnvTfAccProviderNamespace, "poolfuse")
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

// poolfuseLeaseTest is the Terraform test harness for one fake BYOC API. creates
// is how many leases the run should have created: 0 for an imported lease, which
// also proves an import-driven plan never replaced it.
func poolfuseLeaseTest(t *testing.T, f *fakeByokAPI, creates int, steps []resource.TestStep) resource.TestCase {
	t.Helper()
	configurePoolfuseAPI(t, f)
	return resource.TestCase{
		ProtoV6ProviderFactories: poolfuseFactories(),
		Steps:                    steps,
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.leaseCreates != creates {
				return fmt.Errorf("created %d leases, want %d", f.leaseCreates, creates)
			}
			return nil
		},
	}
}

// TestAccByokLeaseCreateWithoutMaxUSD is finding 1: omitting max_usd is the
// documented "use the key budget" path, so the apply must record the ceiling the
// API enforced and the next plan must be empty instead of failing with
// "Provider produced inconsistent result after apply" and tainting a live lease.
func TestAccByokLeaseCreateWithoutMaxUSD(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	f.checkLease = func(spec client.ByokLeaseSpec) {
		if spec.MaxUSD != "" {
			f.t.Errorf("max_usd was sent as %q although the configuration omits it", spec.MaxUSD)
		}
	}
	config := poolfuseHeader + `
resource "poolfuse_byok_lease" "test" {
  credential_id = "` + byokRelayID + `"
  hostname      = "byok-lease"
  region        = "fsn1"
  plan_id       = "cx22"
  image_id      = "42"
  password      = "abcdefghijklmnopqrstuvwx"
  ttl_seconds   = 3600
}
`
	test := poolfuseLeaseTest(t, f, 1, []resource.TestStep{
		{
			Config: config,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(poolfuseLeaseAddress, "id", byokTestLeaseID),
				// The API reports the ceiling it enforced for the key budget.
				resource.TestCheckResourceAttr(poolfuseLeaseAddress, "max_usd", "1.00"),
			),
		},
		{
			// A recorded ceiling the configuration never set must not plan a
			// change, let alone a replacement.
			Config:           config,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
		},
	})
	resource.Test(t, test)
}

// TestAccByokLeaseCreateWithMaxUSDSpelling is finding 2's create half: the
// configuration spells the ceiling "1" and the API answers with its canonical
// "1.00". The plan after apply must be empty, not a replacement.
func TestAccByokLeaseCreateWithMaxUSDSpelling(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	f.checkLease = func(spec client.ByokLeaseSpec) {
		if spec.MaxUSD != "1" {
			f.t.Errorf("max_usd was sent as %q, want the configured spelling 1", spec.MaxUSD)
		}
	}
	config := poolfuseHeader + `
resource "poolfuse_byok_lease" "test" {
  credential_id = "` + byokRelayID + `"
  hostname      = "byok-lease"
  region        = "fsn1"
  plan_id       = "cx22"
  image_id      = "42"
  password      = "abcdefghijklmnopqrstuvwx"
  ttl_seconds   = 3600
  max_usd       = "1"
}
`
	test := poolfuseLeaseTest(t, f, 1, []resource.TestStep{
		{
			Config: config,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(poolfuseLeaseAddress, "id", byokTestLeaseID),
				resource.TestCheckResourceAttr(poolfuseLeaseAddress, "max_usd", "1"),
			),
		},
		{
			Config:           config,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
		},
	})
	resource.Test(t, test)
}

// byokLeaseImportConfig is the configuration a Coder template writes for a lease
// it imports: the read API's native placement and lifetime, the access the API
// cannot return, and the ceiling. hostname, user_data and the native aliases are
// left out because the read API does not return them and the docs say so.
func byokLeaseImportConfig() string {
	return poolfuseHeader + `
resource "poolfuse_byok_lease" "test" {
  credential_id   = "` + byokRelayID + `"
  region          = "fsn1"
  plan_id         = "cx22"
  image_id        = "42"
  ttl_seconds     = 3600
  ssh_public_keys = ["` + testLeasePublicKey + `"]
  labels          = { env = "test" }
  max_usd         = "1.00"
}
`
}

// TestAccByokLeaseImportPlanKeepsLease is finding 2's import half and finding 4c:
// import a lease that Terraform did not create, then plan the configuration a
// Coder template writes for it. The read API returns max_usd as "1.00" and never
// returns the SSH keys, so neither may replace the running, billable server; the
// access is adopted in place and the plan after that apply is empty.
func TestAccByokLeaseImportPlanKeepsLease(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	f.checkLease = func(spec client.ByokLeaseSpec) {
		f.t.Errorf("an import-driven plan created a lease: %+v", spec)
	}
	config := byokLeaseImportConfig()
	test := poolfuseLeaseTest(t, f, 0, []resource.TestStep{
		{
			ResourceName:       poolfuseLeaseAddress,
			Config:             config,
			ImportState:        true,
			ImportStatePersist: true,
			ImportStateId:      byokTestLeaseID,
		},
		{
			// The imported state records no access, so this plan adopts the
			// configured SSH keys in place. A replacement would delete and
			// re-create the running lease, so assert the action before Terraform
			// applies anything; CheckDestroy also pins that nothing was created.
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(poolfuseLeaseAddress, plancheck.ResourceActionUpdate),
			}},
			// Applying the adoption records the SSH keys in state; nothing is
			// sent to the API.
			Check: resource.TestCheckResourceAttr(poolfuseLeaseAddress, "ssh_public_keys.#", "1"),
		},
		{
			// The plan Terraform checks after the adoption apply must be empty.
			Config:           config,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
		},
	})
	resource.Test(t, test)
}

// TestAccByokLeaseImportVerifiesState is the other half of finding 4c: the import
// must recover every attribute the read API returns and leave the create-only
// values (creation_token, hostname, the initial access) unset, which is what
// makes the ignore list above sufficient.
func TestAccByokLeaseImportVerifiesState(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	f.checkLease = func(spec client.ByokLeaseSpec) {
		if spec.MaxUSD != "1.00" || spec.Password != "abcdefghijklmnopqrstuvwx" {
			f.t.Errorf("unexpected lease create payload: %+v", spec)
		}
	}
	createConfig := poolfuseHeader + `
resource "poolfuse_byok_lease" "test" {
  credential_id = "` + byokRelayID + `"
  hostname      = "byok-lease"
  region        = "fsn1"
  plan_id       = "cx22"
  image_id      = "42"
  ttl_seconds   = 3600
  password      = "abcdefghijklmnopqrstuvwx"
  labels        = { env = "test" }
  max_usd       = "1.00"
}
`
	test := poolfuseLeaseTest(t, f, 1, []resource.TestStep{
		{
			Config: createConfig,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(poolfuseLeaseAddress, "id", byokTestLeaseID),
				resource.TestCheckResourceAttr(poolfuseLeaseAddress, "hostname", "byok-lease"),
				resource.TestCheckResourceAttr(poolfuseLeaseAddress, "max_usd", "1.00"),
			),
		},
		{
			ResourceName:      poolfuseLeaseAddress,
			ImportState:       true,
			ImportStateVerify: true,
			ImportStateVerifyIgnore: []string{
				"creation_token", "hostname", "user_data", "ssh_public_keys", "ssh_keys", "password",
			},
		},
	})
	resource.Test(t, test)
}

// TestAccByokLeaseImportOmittingMaxUSD is finding 2's boundary and finding 4d:
// after an import, a configuration that never set max_usd must plan nothing, even
// though state records the ceiling the API enforced.
func TestAccByokLeaseImportOmittingMaxUSD(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	f.checkLease = func(spec client.ByokLeaseSpec) {
		f.t.Errorf("an import-driven plan created a lease: %+v", spec)
	}
	config := poolfuseHeader + `
resource "poolfuse_byok_lease" "test" {
  credential_id = "` + byokRelayID + `"
  region        = "fsn1"
  plan_id       = "cx22"
  image_id      = "42"
  ttl_seconds   = 3600
  labels        = { env = "test" }
}
`
	test := poolfuseLeaseTest(t, f, 0, []resource.TestStep{
		{
			ResourceName:       poolfuseLeaseAddress,
			Config:             config,
			ImportState:        true,
			ImportStatePersist: true,
			ImportStateId:      byokTestLeaseID,
		},
		{
			// The imported state records "1.00" while the configuration is
			// silent: that is a computed value, not a request to remove it.
			Config:           config,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
		},
	})
	resource.Test(t, test)
}

// leaseCreateBody returns the field map of the create-th lease POST (1-based),
// recorded by the fake, and whether that many creates happened.
func leaseCreateBody(f *fakeByokAPI, create int) (map[string]json.RawMessage, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if create < 1 || create > len(f.leaseBodies) {
		return nil, false
	}
	return f.leaseBodies[create-1], true
}

// TestAccByokLeaseReplacementOmitsMaxUSD is finding 2: max_usd is create-only and
// the read API returns the ceiling it enforced, so a lease created without one
// records it. A later replacement must not send that recorded amount back: the
// configuration never asked for a ceiling, and sending it would bill a limit the
// user never configured.
func TestAccByokLeaseReplacementOmitsMaxUSD(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	// The replacement lease enforces a different ceiling, so the state must
	// record what the API accepted for the new lease, not the old lease's "1.00".
	f.leaseCeilings = []string{"1.00", "0.50"}
	f.checkLease = func(spec client.ByokLeaseSpec) {
		if spec.MaxUSD != "" {
			f.t.Errorf("a create sent max_usd %q although the configuration omits it", spec.MaxUSD)
		}
	}
	config := func(image string) string {
		return poolfuseHeader + `
resource "poolfuse_byok_lease" "test" {
  credential_id = "` + byokRelayID + `"
  hostname      = "byok-lease"
  region        = "fsn1"
  plan_id       = "cx22"
  image_id      = "` + image + `"
  password      = "abcdefghijklmnopqrstuvwx"
  ttl_seconds   = 3600
}
`
	}
	noMaxUSD := func(create int) resource.TestCheckFunc {
		return func(*terraform.State) error {
			body, ok := leaseCreateBody(f, create)
			if !ok {
				return fmt.Errorf("lease create %d was not recorded", create)
			}
			if value, sent := body["maxUsd"]; sent {
				return fmt.Errorf("lease create %d sent maxUsd = %s although the configuration omits max_usd", create, value)
			}
			return nil
		}
	}
	test := poolfuseLeaseTest(t, f, 2, []resource.TestStep{
		{
			Config: config("42"),
			Check: resource.ComposeTestCheckFunc(
				// The API reports the ceiling it enforced for the key budget.
				resource.TestCheckResourceAttr(poolfuseLeaseAddress, "max_usd", "1.00"),
				noMaxUSD(1),
			),
		},
		{
			// A different image replaces the lease: destroy the old one, then
			// create the new one from the configuration alone.
			Config: config("43"),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(poolfuseLeaseAddress, plancheck.ResourceActionDestroyBeforeCreate),
			}},
			Check: resource.ComposeTestCheckFunc(
				// The replacement records the ceiling its own create enforced.
				resource.TestCheckResourceAttr(poolfuseLeaseAddress, "max_usd", "0.50"),
				noMaxUSD(2),
			),
		},
	})
	resource.Test(t, test)
}

// TestAccByokLeaseRemovingPasswordKeepsLease is finding 4: the password is
// installed at creation and the read API never returns it, so removing it from an
// existing lease's configuration keeps the recorded value instead of replacing a
// running, billable server. ssh_public_keys already behaved this way.
func TestAccByokLeaseRemovingPasswordKeepsLease(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	f.checkLease = func(spec client.ByokLeaseSpec) {
		if spec.Password != "abcdefghijklmnopqrstuvwx" {
			f.t.Errorf("password was sent as %q, want the configured value", spec.Password)
		}
	}
	config := func(access string) string {
		return poolfuseHeader + `
resource "poolfuse_byok_lease" "test" {
  credential_id = "` + byokRelayID + `"
  hostname      = "byok-lease"
  region        = "fsn1"
  plan_id       = "cx22"
  image_id      = "42"
` + access + `
  ttl_seconds   = 3600
}
`
	}
	withPassword := config(`  password      = "abcdefghijklmnopqrstuvwx"`)
	without := config("")
	test := poolfuseLeaseTest(t, f, 1, []resource.TestStep{
		{
			Config: withPassword,
			Check:  resource.TestCheckResourceAttr(poolfuseLeaseAddress, "password", "abcdefghijklmnopqrstuvwx"),
		},
		{
			// Nothing changed: the recorded password is create-only, not a
			// difference Terraform has to act on.
			Config:           without,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			Check:            resource.TestCheckResourceAttr(poolfuseLeaseAddress, "password", "abcdefghijklmnopqrstuvwx"),
		},
	})
	resource.Test(t, test)
}
