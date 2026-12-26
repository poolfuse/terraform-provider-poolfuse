package provider

import (
	"fmt"
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

// setRead404 flips a fake API into answering GET/DELETE with one 404 shape.
func setManaged404(f *fakeAPI, kind string) func() {
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.read404 = kind
	}
}

func setByok404(f *fakeByokAPI, server, lease string) func() {
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.server404, f.lease404 = server, lease
	}
}

func setManagedDelete404(f *fakeAPI, kind string) func() {
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.read404, f.delete404 = "", kind
	}
}

func setByokDelete404(f *fakeByokAPI, action, lease string) func() {
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.server404, f.lease404 = "", ""
		f.action404, f.leaseDelete404 = action, lease
	}
}

// TestAccServerKeepsStateOnUntyped404 pins that a proxy HTML 404 and the
// router's "Route not found" 404 (src/entrypoints/http-app.ts) fail refresh with
// an error and keep the running managed server in state. Only the resource
// envelope may remove it.
func TestAccServerKeepsStateOnUntyped404(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := startFakeAPI(t)
	config := serverConfig("small", true, "", "{}", `["key-1"]`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   setManaged404(f, "html"),
				Config:      config,
				ExpectError: regexp.MustCompile(`Could not read PoolFuse server`),
			},
			{
				PreConfig:   setManaged404(f, "route"),
				Config:      config,
				ExpectError: regexp.MustCompile(`Could not read PoolFuse server`),
			},
			{
				PreConfig:   setManagedDelete404(f, "html"),
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Could not verify PoolFuse server deletion`),
			},
			{
				PreConfig:   setManagedDelete404(f, "route"),
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Could not verify PoolFuse server deletion`),
			},
			{
				PreConfig: setManagedDelete404(f, ""),
				Config:    config,
			},
			{
				PreConfig:        setManaged404(f, ""),
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestAccByokServerKeepsStateOnUntyped404 is the BYOC server half.
func TestAccByokServerKeepsStateOnUntyped404(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	configureFakeAPI(t, f)
	config := testHeader + `
resource "monovps_byok_server" "test" {
  credential_id   = "` + byokRelayID + `"
  hostname        = "byok-server"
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
			{Config: config},
			{
				PreConfig:   setByok404(f, "html", ""),
				Config:      config,
				ExpectError: regexp.MustCompile(`Could not read BYOC server`),
			},
			{
				PreConfig:   setByok404(f, "route", ""),
				Config:      config,
				ExpectError: regexp.MustCompile(`Could not read BYOC server`),
			},
			{
				PreConfig:   setByokDelete404(f, "html", ""),
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Could not terminate BYOC server`),
			},
			{
				PreConfig:   setByokDelete404(f, "route", ""),
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Could not terminate BYOC server`),
			},
			{
				PreConfig: setByokDelete404(f, "", ""),
				Config:    config,
			},
			{
				PreConfig:        setByok404(f, "", ""),
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.serverCreates != 1 {
				return fmt.Errorf("untyped 404 duplicated the server: %d creates", f.serverCreates)
			}
			return nil
		},
	})
}

// TestAccByokServerKeepsIDAfterStatusFailure pins the BYOC server half of the
// partial-apply rule: a failed readiness poll must leave the created server in
// state, untainted, so the next apply refreshes it instead of creating another.
func TestAccByokServerKeepsIDAfterStatusFailure(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	f.serverGetFails = 1
	configureFakeAPI(t, f)
	config := testHeader + `
resource "monovps_byok_server" "test" {
  credential_id   = "` + byokRelayID + `"
  hostname        = "byok-server"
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
				Check:  resource.TestCheckResourceAttr(byokServerAddress, "id", byokTestServerID),
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.TestCheckResourceAttr(byokServerAddress, "id", byokTestServerID),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.serverCreates != 1 {
				return fmt.Errorf("a failed status poll created %d servers", f.serverCreates)
			}
			return nil
		},
	})
}

// TestAccByokLeaseKeepsStateOnUntyped404 is the lease half: neither shape may
// remove a running lease, and only the typed envelope may reach the lineage
// error.
func TestAccByokLeaseKeepsStateOnUntyped404(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	configureFakeAPI(t, f)
	config := testHeader + `
resource "monovps_byok_lease" "test" {
  credential_id = "` + byokRelayID + `"
  hostname      = "byok-lease"
  region        = "fsn1"
  plan_id       = "cx23"
  image_id      = "ubuntu-24.04"
  password      = "abcdefghijklmnopqrstuvwx"
  ttl_seconds   = 900
  max_usd       = "0.120"
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   setByok404(f, "", "html"),
				Config:      config,
				ExpectError: regexp.MustCompile(`Could not read BYOC lease`),
			},
			{
				PreConfig:   setByok404(f, "", "route"),
				Config:      config,
				ExpectError: regexp.MustCompile(`Could not read BYOC lease`),
			},
			{
				PreConfig:   setByokDelete404(f, "", "html"),
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Could not confirm BYOC lease`),
			},
			{
				PreConfig:   setByokDelete404(f, "", "route"),
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Could not confirm BYOC lease`),
			},
			{
				PreConfig: setByokDelete404(f, "", ""),
				Config:    config,
			},
			{
				PreConfig:        setByok404(f, "", ""),
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.leaseCreates != 1 {
				return fmt.Errorf("untyped 404 duplicated the lease: %d creates", f.leaseCreates)
			}
			return nil
		},
	})
}

// TestAccByokLeaseKeepsIDAfterPollFailure pins the partial-apply rule: when the
// POST created a lease but the readiness poll fails, the created id must stay in
// state (untainted) so the next apply refreshes it instead of creating a second
// billable lease.
func TestAccByokLeaseKeepsIDAfterPollFailure(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := startGenerationAPI(t)
	// The POST answers with a sparse "provisioning" accept body and the very
	// next read fails: only the id from the accept body can reach state.
	f.acceptState = "provisioning"
	f.getFailFrom, f.getFailTo = 1, 1
	config := generationConfig()
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr(generationLeaseAddress, "id", "l0000000000000000000000000000001"),
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.TestCheckResourceAttr(generationLeaseAddress, "id", "l0000000000000000000000000000001"),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.created != 1 {
				return fmt.Errorf("a failed poll created %d leases", f.created)
			}
			return nil
		},
	})
}

// TestAccByokLeaseTerminalCreateKeepsLease pins the last partial-apply hole: a
// create whose first read is already failed must still record the lease. The
// fake refuses the absent-confirmation delete of that failed lease, so a second
// apply cannot mint a second billable lease; it stops on the recorded one.
func TestAccByokLeaseTerminalCreateKeepsLease(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for CLI acceptance tests")
	}
	f := startGenerationAPI(t)
	f.failNewLease = "failed"
	f.serverID = "srv-failed-1"
	f.deleteRefuses = true
	config := generationConfig()
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		Steps: []resource.TestStep{
			{
				// The POST and its first read both report a failed lease.
				Config:      config,
				ExpectError: regexp.MustCompile(`failed during this apply`),
			},
			{
				// The failed lease is in state, so the next apply stops on its
				// unconfirmed delete instead of creating a replacement.
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)still records.*srv-failed-1`),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.deleteRefuses = false
				},
				Config:  config,
				Destroy: true,
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.created != 1 {
				return fmt.Errorf("a terminal create minted %d leases", f.created)
			}
			if f.deleted != 1 {
				return fmt.Errorf("the recorded failed lease was not destroyed: %d deletes", f.deleted)
			}
			return nil
		},
	})
}
