package provider

import (
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

// TestLeaseMaxUSDApplyE2E proves the max_usd contract through the real Terraform
// and OpenTofu CLIs, not through the provider's own plan code. max_usd is fixed
// at create, so it behaves like every other create-only attribute: the plan says
// the lease must be replaced, and the apply replaces it.
//
//   - (a) a known change ("1.00" -> "2.00") plans "forces replacement", the apply
//     destroys and creates with the new ceiling, and the next plan is empty;
//   - (b) an amount Terraform only learns during apply (`terraform_data` created
//     by the same apply) plans "forces replacement" too, and the apply performs a
//     clean replacement instead of failing with "Provider produced inconsistent
//     final plan" or with an in-place update the API cannot perform;
//   - (c) a decimal-equal spelling ("36" for "36.00") is not a change;
//   - (d) dropping max_usd from the configuration is not a change either: the
//     recorded ceiling stays.
//
// The suite needs the provider filesystem mirror that scripts/tftest.sh builds,
// which is also what puts both CLIs on PATH. It skips under `go test ./...`.
func TestLeaseMaxUSDApplyE2E(t *testing.T) {
	if os.Getenv("TF_CLI_CONFIG_FILE") == "" {
		t.Skip("needs the provider filesystem mirror; run scripts/tftest.sh")
	}
	for _, test := range []struct{ name, env, fallback string }{
		{name: "terraform", env: "TERRAFORM", fallback: "terraform"},
		{name: "tofu", env: "TOFU", fallback: "tofu"},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			cli := os.Getenv(test.env)
			if cli == "" {
				cli = test.fallback
			}
			path, err := exec.LookPath(cli)
			if err != nil {
				t.Skipf("%s not found", cli)
			}
			runMaxUSDApplyE2E(t, path)
		})
	}
}

func runMaxUSDApplyE2E(t *testing.T, cli string) {
	t.Helper()
	f := &fakeByokAPI{t: t, credentials: make(map[string]client.ByokCredential)}
	f.checkLease = func(client.ByokLeaseSpec) {}
	api := httptest.NewServer(f)
	t.Cleanup(api.Close)

	dir := t.TempDir()
	header := fmt.Sprintf(`
terraform {
  required_providers {
    poolfuse = {
      source = "poolfuse/poolfuse"
    }
  }
}

provider "poolfuse" {
  api_url    = %q
  api_key_id = "fake-key"
  api_secret = "fake-secret"
}
`, api.URL)
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(header+body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, error) {
		t.Helper()
		cmd := exec.Command(cli, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "TF_IN_AUTOMATION=1", "CHECKPOINT_DISABLE=1")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	mustRun := func(args ...string) string {
		t.Helper()
		out, err := run(args...)
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", cli, strings.Join(args, " "), err, out)
		}
		return out
	}
	created := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.leaseCreates
	}
	ceilings := func() []string {
		f.mu.Lock()
		defer f.mu.Unlock()
		var sent []string
		for _, body := range f.leaseBodies {
			value, ok := body["maxUsd"]
			if !ok {
				sent = append(sent, "<omitted>")
				continue
			}
			sent = append(sent, string(value))
		}
		return sent
	}

	const resource = `
resource "poolfuse_byok_lease" "test" {
  credential_id = "` + byokRelayID + `"
  hostname      = "byok-lease"
  region        = "fsn1"
  plan_id       = "cx22"
  image_id      = "42"
  password      = "abcdefghijklmnopqrstuvwx"
  ttl_seconds   = 3600
`
	stateMaxUSD := func(t *testing.T) string {
		t.Helper()
		state := mustRun("state", "show", "-no-color", "poolfuse_byok_lease.test")
		for _, line := range strings.Split(state, "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 3 && fields[0] == "max_usd" && fields[1] == "=" {
				return strings.Trim(fields[2], `"`)
			}
		}
		t.Fatalf("state does not record max_usd:\n%s", state)
		return ""
	}
	mustBeUnchanged := func(t *testing.T, label, plan string) {
		t.Helper()
		if !strings.Contains(plan, "No changes.") {
			t.Fatalf("%s: the plan is not empty:\n%s", label, plan)
		}
		if strings.Contains(plan, "forces replacement") || strings.Contains(plan, "must be replaced") || strings.Contains(plan, "will be replaced") {
			t.Fatalf("an unchanged ceiling planned a replacement:\n%s", plan)
		}
	}
	mustReplace := func(t *testing.T, label, plan string) {
		t.Helper()
		if !strings.Contains(plan, "forces replacement") {
			t.Fatalf("%s: the plan does not show the ceiling as forcing replacement:\n%s", label, plan)
		}
		if !strings.Contains(plan, "must be replaced") && !strings.Contains(plan, "will be replaced") {
			t.Fatalf("%s: the plan does not mark the lease as replaced:\n%s", label, plan)
		}
	}

	write(resource + `  max_usd = "1.00"
}
`)
	mustRun("init", "-input=false", "-no-color")
	mustRun("apply", "-auto-approve", "-no-color")
	if got := created(); got != 1 {
		t.Fatalf("first apply created %d leases, want 1", got)
	}
	if got := stateMaxUSD(t); got != "1.00" {
		t.Fatalf("first apply recorded max_usd = %q, want the configured 1.00", got)
	}
	if sent := ceilings(); len(sent) != 1 || sent[0] != `"1.00"` {
		t.Fatalf("lease create bodies sent max_usd %v, want the first create to send 1.00", sent)
	}

	// (a) A known change is a replacement, and the plan says so.
	write(resource + `  max_usd = "2.00"
}
`)
	plan := mustRun("plan", "-no-color")
	mustReplace(t, "plan", plan)
	mustRun("apply", "-auto-approve", "-no-color")
	if got := created(); got != 2 {
		t.Fatalf("changing the ceiling created %d leases in total, want 2", got)
	}
	if got := stateMaxUSD(t); got != "2.00" {
		t.Fatalf("the replacement recorded max_usd = %q, want 2.00", got)
	}
	if sent := ceilings(); len(sent) != 2 || sent[1] != `"2.00"` {
		t.Fatalf("lease create bodies sent max_usd %v, want the replacement to send 2.00", sent)
	}
	mustBeUnchanged(t, "next plan", mustRun("plan", "-no-color"))

	// (b) An amount Terraform learns only during apply is a replacement too. The
	// plan cannot compare it, so it says "forces replacement" (known after apply)
	// instead of claiming an in-place update the apply can never perform. The
	// output of a resource created by the same apply is unknown at plan time and
	// known once the apply has run, so the following plan is empty.
	write(`
resource "terraform_data" "budget" {
  input = "36"
}
` + resource + `  max_usd = "${terraform_data.budget.output}.00"
}
`)
	plan = mustRun("plan", "-no-color")
	mustReplace(t, "plan", plan)
	if !strings.Contains(plan, "(known after apply)") {
		t.Fatalf("the plan does not carry the apply-time ceiling:\n%s", plan)
	}
	out := mustRun("apply", "-auto-approve", "-no-color")
	if strings.Contains(out, "inconsistent final plan") || strings.Contains(out, "inconsistent result") {
		t.Fatalf("the replacement broke Terraform's plan consistency:\n%s", out)
	}
	if got := created(); got != 3 {
		t.Fatalf("the apply-time ceiling created %d leases in total, want 3", got)
	}
	if sent := ceilings(); len(sent) != 3 || sent[2] != `"36.00"` {
		t.Fatalf("lease create bodies sent max_usd %v, want the third create to send 36.00", sent)
	}
	if got := stateMaxUSD(t); got != "36.00" {
		t.Fatalf("the replacement recorded max_usd = %q, want the configured 36.00", got)
	}
	mustBeUnchanged(t, "next plan", mustRun("plan", "-no-color"))

	// (c) A decimal-equal spelling is the same ceiling: never a replacement. The
	// plan records the configured spelling ("36" for the recorded "36.00"), the
	// apply is an in-place update that makes no API call, and the next plan is
	// empty. Both CLIs see the difference as a textual attribute change, so the
	// update itself is the only way to converge on the spelling the user wrote.
	write(`
resource "terraform_data" "budget" {
  input = "36"
}
` + resource + `  max_usd = "36"
}
`)
	plan = mustRun("plan", "-no-color")
	if strings.Contains(plan, "forces replacement") || strings.Contains(plan, "must be replaced") || strings.Contains(plan, "will be replaced") {
		t.Fatalf("a decimal-equal spelling planned a replacement:\n%s", plan)
	}
	if !strings.Contains(plan, `"36.00" -> "36"`) {
		t.Fatalf("the plan does not record the configured spelling:\n%s", plan)
	}
	mustRun("apply", "-auto-approve", "-no-color")
	if got := created(); got != 3 {
		t.Fatalf("the equal spelling created a lease: %d creates", got)
	}
	if got := stateMaxUSD(t); got != "36" {
		t.Fatalf("the equal spelling recorded max_usd = %q, want the configured 36", got)
	}
	mustBeUnchanged(t, "plan after a decimal-equal spelling", mustRun("plan", "-no-color"))

	// (d) Dropping max_usd from the configuration is not a change either: the
	// recorded ceiling stays, without an update and without a replacement.
	write(`
resource "terraform_data" "budget" {
  input = "36"
}
` + resource + `
}
`)
	mustBeUnchanged(t, "plan without max_usd", mustRun("plan", "-no-color"))
	mustRun("apply", "-auto-approve", "-no-color")
	if got := created(); got != 3 {
		t.Fatalf("omitting max_usd created a lease: %d creates", got)
	}
	if got := stateMaxUSD(t); got != "36" {
		t.Fatalf("omitting max_usd recorded %q, want the kept 36", got)
	}
}
