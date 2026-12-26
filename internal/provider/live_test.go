//go:build live

package provider

// Live acceptance test for the PoolFuse Terraform/OpenTofu provider (DECISIONS §11, build item 13).
//
// It applies one real BYOC lease through the provider and the public API, then destroys it and
// proves provider-confirmed absence. It never creates a managed (wallet-billed) server. The file
// is behind the `live` build tag; the tests skip unless POOLFUSE_LIVE=1 (or the legacy
// MONOVPS_LIVE=1) and TF_ACC=1.
//
// Runbook: docs/live-test.md in this repository.

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

const liveLeaseAddress = "poolfuse_byok_lease.test"

type liveEnvConfig struct {
	credentialID string
	region       string
	plan         string
	image        string
	sshPublicKey string
	maxUSD       string
	ttlSeconds   int64
}

func liveEnv(t *testing.T, name, fallback string) string {
	t.Helper()
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	if fallback != "" {
		return fallback
	}
	t.Fatalf("%s is required for the live Terraform test; see docs/live-test.md", name)
	return ""
}

func requireLive(t *testing.T) liveEnvConfig {
	t.Helper()
	if !liveEnabled() {
		t.Skip("set POOLFUSE_LIVE=1 (and TF_ACC=1) to run the live Terraform test")
	}
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 for acceptance tests")
	}
	ttl := int64(900)
	if raw := strings.TrimSpace(os.Getenv("TF_LIVE_TTL_SECONDS")); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 300 || value > 2592000 {
			t.Fatalf("TF_LIVE_TTL_SECONDS must be an integer between 300 and 2592000, got %q", raw)
		}
		ttl = value
	}
	config := liveEnvConfig{
		credentialID: liveEnv(t, "TF_LIVE_BYOK_CREDENTIAL_ID", ""),
		region:       liveEnv(t, "TF_LIVE_REGION", ""),
		plan:         liveEnv(t, "TF_LIVE_PLAN", ""),
		image:        liveEnv(t, "TF_LIVE_IMAGE", ""),
		sshPublicKey: liveEnv(t, "TF_LIVE_SSH_PUBLIC_KEY", ""),
		maxUSD:       strings.TrimSpace(os.Getenv("TF_LIVE_MAX_USD")),
		ttlSeconds:   ttl,
	}
	if !strings.Contains(config.sshPublicKey, "ssh-") {
		t.Fatalf("TF_LIVE_SSH_PUBLIC_KEY must be one OpenSSH public key")
	}
	// The provider resolves these itself; fail early with a named variable instead of a plan error.
	for _, names := range [][]string{{envAPIKeyID, legacyEnvAPIKeyID}, {envAPISecret, legacyEnvAPISecret}} {
		if envValue(names...) == "" {
			t.Fatalf("%s is required for the live Terraform test", names[0])
		}
	}
	return config
}

// liveEnabled reads the POOLFUSE_LIVE gate first and then the legacy MONOVPS_LIVE
// gate, matching the provider's environment fallback.
func liveEnabled() bool {
	return envValue("POOLFUSE_LIVE", "MONOVPS_LIVE") == "1"
}

func liveClient(t *testing.T) *client.Client {
	t.Helper()
	origin := envValue(envAPIURL, legacyEnvAPIURL)
	if origin == "" {
		origin = client.DefaultURL
	}
	c, err := client.New(origin, envValue(envAPIKeyID, legacyEnvAPIKeyID), envValue(envAPISecret, legacyEnvAPISecret))
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}
	return c
}

func liveLeaseConfig(config liveEnvConfig, token, hostname string) string {
	maxUSD := ""
	if config.maxUSD != "" {
		maxUSD = fmt.Sprintf("  max_usd          = %q\n", config.maxUSD)
	}
	return testHeader + fmt.Sprintf(`
resource "poolfuse_byok_lease" "test" {
  creation_token  = %q
  hostname        = %q
  credential_id   = %q
  plan_id         = %q
  region          = %q
  image_id        = %q
  ttl_seconds     = %d
%s  ssh_public_keys = [%q]
}
`, token, hostname, config.credentialID, config.plan, config.region, config.image, config.ttlSeconds, maxUSD, config.sshPublicKey)
}

// leaseIsAbsent proves "gone" before the test can pass: it polls until the lease is deleted with
// provider-confirmed absence, or the API returns 404 because the row was compacted. A terminal
// state other than deleted, or a lease still visible after the deadline, is a failure.
func leaseIsAbsent(ctx context.Context, c *client.Client, id string) error {
	deadline := time.Now().Add(5 * time.Minute)
	for {
		lease, err := c.GetByokLease(ctx, id)
		if err != nil {
			if client.IsNotFound(err) {
				return nil
			}
			return err
		}
		if lease.ConfirmedDeleted() {
			return nil
		}
		if lease.State == "failed" || lease.State == "needs_attention" {
			return fmt.Errorf("lease %s ended in %s instead of deleted", id, lease.State)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("lease %s is still %s (absence confirmed: %v)", id, lease.State, lease.AbsenceConfirmed)
		}
		time.Sleep(5 * time.Second)
	}
}

// TestAccLiveByokLease applies one bounded BYOC lease, checks the running server, destroys it,
// and verifies provider-confirmed absence.
func TestAccLiveByokLease(t *testing.T) {
	config := requireLive(t)
	token := "mcbp-lt-tf-" + uuid.NewString()
	hostname := "mcbp-lt-tf-" + uuid.NewString()[:8]
	var leaseID string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(),
		CheckDestroy: func(state *terraform.State) error {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			for _, res := range state.RootModule().Resources {
				if res.Type != "poolfuse_byok_lease" || res.Primary.ID == "" {
					continue
				}
				if err := leaseIsAbsent(ctx, liveClient(t), res.Primary.ID); err != nil {
					return err
				}
				t.Logf("live-tf destroyed lease=%s confirmed absent", res.Primary.ID)
			}
			return nil
		},
		Steps: []resource.TestStep{{
			Config: liveLeaseConfig(config, token, hostname),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(liveLeaseAddress, "state", "running"),
				resource.TestCheckResourceAttrSet(liveLeaseAddress, "id"),
				resource.TestCheckResourceAttrSet(liveLeaseAddress, "ipv4"),
				resource.TestCheckResourceAttrSet(liveLeaseAddress, "expires_at"),
				resource.TestCheckResourceAttr(liveLeaseAddress, "absence_confirmed", "false"),
				func(state *terraform.State) error {
					leaseID = state.RootModule().Resources[liveLeaseAddress].Primary.ID
					return nil
				},
			),
		}},
	})
	// resource.Test destroyed the lease and CheckDestroy proved absence. Read it back once more so
	// a leak cannot hide behind a missing state entry.
	if leaseID == "" {
		t.Fatal("the test never captured a lease ID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := leaseIsAbsent(ctx, liveClient(t), leaseID); err != nil {
		t.Fatalf("post-destroy absence check: %v", err)
	}
	t.Logf("live-tf result=pass lease=%s token=%s ttl=%ds", leaseID, token, config.ttlSeconds)
}

// TestLiveByokLeaseOrphans is the post-run orphan check. It fails for a lease in a non-terminal
// state that this key created. It never deletes: an operator decides.
func TestLiveByokLeaseOrphans(t *testing.T) {
	if !liveEnabled() {
		t.Skip("set POOLFUSE_LIVE=1 to run the live Terraform orphan check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	leases, err := liveClient(t).ListByokLeases(ctx, "")
	if err != nil {
		t.Fatalf("ListByokLeases: %v", err)
	}
	var active []string
	for _, lease := range leases {
		switch lease.State {
		// failed is reported, never deleted: the server may still exist.
		case "provisioning", "running", "deleting", "overdue", "needs_attention", "failed":
			active = append(active, fmt.Sprintf("%s:%s", lease.ID, lease.State))
		}
	}
	if len(active) != 0 {
		t.Fatalf("live-tf orphans=%d leases=%s", len(active), strings.Join(active, ","))
	}
	t.Logf("live-tf orphans=0")
}
