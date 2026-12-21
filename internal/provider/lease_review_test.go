package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func leaseStateModel(id, state string) byokLeaseModel {
	return byokLeaseModel{
		ID: types.StringValue(id), State: types.StringValue(state),
		TTLSeconds:      types.Int64Null(),
		byokAccessModel: byokAccessModel{SSHPublicKeys: types.ListNull(types.StringType), Password: types.StringNull()},
		CredentialID:    types.StringNull(), PlanID: types.StringNull(),
		Region: types.StringNull(), ImageID: types.StringNull(),
		MaxUSD: types.StringNull(), Hostname: types.StringNull(),
		SSHKeys: types.ListNull(types.StringType), Labels: types.MapNull(types.StringType),
	}
}

// TestByokLeaseDeleteTreatsFailedWithoutServerAsTerminal pins TF-1's one safe
// case: the API records no provider server for the failed lease, so nothing
// exists to bill and destroy succeeds without waiting for absence.
func TestByokLeaseDeleteTreatsFailedWithoutServerAsTerminal(t *testing.T) {
	const id = "l0000000000000000000000000000001"
	var deletes, gets int
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			deletes++
			fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, "failed", nil, false))
		default:
			gets++
		}
	})
	r := &byokLeaseResource{client: c}
	sch := schemaFor(t, r)
	state := stateFor(t, sch, leaseStateModel(id, ""))
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("failed lease without a server id: %v", resp.Diagnostics)
	}
	if deletes != 1 || gets != 0 {
		t.Fatalf("deletes = %d, gets = %d", deletes, gets)
	}
}

// TestByokLeaseDeleteRefusesFailedWithServerID pins TF-1: `failed` does not
// require confirmed absence, and the projection keeps the last known server id,
// so destroy must fail and name the server instead of reporting success over a
// billable VM.
func TestByokLeaseDeleteRefusesFailedWithServerID(t *testing.T) {
	const id = "l0000000000000000000000000000003"
	serverID := "srv-77"
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, "failed", &serverID, false))
	})
	r := &byokLeaseResource{client: c}
	sch := schemaFor(t, r)
	state := stateFor(t, sch, leaseStateModel(id, "running"))
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("destroy reported success for a failed lease with a recorded server")
	}
	detail := resp.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(detail, id) || !strings.Contains(detail, serverID) || !strings.Contains(detail, "provider console") {
		t.Fatalf("error must name the lease, the server and the console: %q", detail)
	}
}

// TestByokLeaseReadKeepsFailedLeaseWithServerID pins the Read half of TF-1.
func TestByokLeaseReadKeepsFailedLeaseWithServerID(t *testing.T) {
	const id = "l0000000000000000000000000000004"
	serverID := "srv-88"
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, "failed", &serverID, false))
	})
	r := &byokLeaseResource{client: c}
	sch := schemaFor(t, r)
	state := stateFor(t, sch, leaseStateModel(id, "running"))
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	if resp.State.Raw.IsNull() {
		t.Fatal("Read dropped a failed lease that still records a provider server")
	}
	var found bool
	for _, d := range resp.Diagnostics {
		if d.Severity() == diag.SeverityWarning && strings.Contains(d.Detail(), serverID) {
			found = true
		}
	}
	if !found {
		t.Fatalf("warning must name the provider server %s: %v", serverID, resp.Diagnostics)
	}
}

// TestByokLeaseReadRemovesFailedLeaseWithoutServer pins the safe removal case.
func TestByokLeaseReadRemovesFailedLeaseWithoutServer(t *testing.T) {
	const id = "l0000000000000000000000000000005"
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, "failed", nil, false))
	})
	r := &byokLeaseResource{client: c}
	sch := schemaFor(t, r)
	state := stateFor(t, sch, leaseStateModel(id, "provisioning"))
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Fatal("Read kept a failed lease that records no provider server")
	}
}

// TestByokLeaseReadKeepsLiveLeaseOn404 pins TF-2: a 404 for a lease last seen
// running is almost always a rotated own-scope key, so state must survive.
func TestByokLeaseReadKeepsLiveLeaseOn404(t *testing.T) {
	const id = "l0000000000000000000000000000006"
	for _, lastState := range []string{"running", "provisioning", "deleting", "overdue", "failed", "needs_attention"} {
		t.Run(lastState, func(t *testing.T) {
			c := unitClient(t, func(w http.ResponseWriter, r *http.Request) { notFoundEnvelope(w) })
			r := &byokLeaseResource{client: c}
			sch := schemaFor(t, r)
			state := stateFor(t, sch, leaseStateModel(id, lastState))
			resp := resource.ReadResponse{State: state}
			r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("a 404 for a live lease was treated as success")
			}
			if !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "lineage") {
				t.Fatalf("error must explain key lineage: %q", resp.Diagnostics.Errors()[0].Detail())
			}
			if resp.State.Raw.IsNull() {
				t.Fatal("a 404 for a live lease removed the state")
			}
		})
	}
}

// TestByokLeaseReadRemovesConfirmedDeletedOn404 pins the terminal 404: only a
// lease whose absence the provider confirmed may leave state.
func TestByokLeaseReadRemovesConfirmedDeletedOn404(t *testing.T) {
	const id = "l0000000000000000000000000000007"
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) { notFoundEnvelope(w) })
	r := &byokLeaseResource{client: c}
	sch := schemaFor(t, r)
	model := leaseStateModel(id, "deleted")
	model.AbsenceConfirmed = types.BoolValue(true)
	state := stateFor(t, sch, model)
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Fatal("a 404 for a confirmed-deleted lease kept the state")
	}
}

// TestByokLeaseUnconfirmedDeletedSurvives404 pins TF-3: the provider itself says
// an unconfirmed deletion still owns cleanup, so a 404 must keep it in Read and
// fail Delete.
func TestByokLeaseUnconfirmedDeletedSurvives404(t *testing.T) {
	const id = "l000000000000000000000000000000c"
	for _, op := range []string{"read", "delete"} {
		t.Run(op, func(t *testing.T) {
			c := unitClient(t, func(w http.ResponseWriter, r *http.Request) { notFoundEnvelope(w) })
			r := &byokLeaseResource{client: c}
			sch := schemaFor(t, r)
			model := leaseStateModel(id, "deleted")
			model.AbsenceConfirmed = types.BoolValue(false)
			state := stateFor(t, sch, model)
			var hasError bool
			var removed bool
			switch op {
			case "read":
				resp := resource.ReadResponse{State: state}
				r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
				hasError, removed = resp.Diagnostics.HasError(), resp.State.Raw.IsNull()
			case "delete":
				resp := resource.DeleteResponse{State: state}
				r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
				hasError, removed = resp.Diagnostics.HasError(), resp.State.Raw.IsNull()
			}
			if !hasError {
				t.Fatalf("%s treated an unconfirmed deletion as absent", op)
			}
			if removed {
				t.Fatalf("%s dropped an unconfirmed deletion from state", op)
			}
		})
	}
}

// TestByokLeaseDeleteWaitsForConfirmedAbsence pins M16: destroy must poll for
// provider-confirmed absence instead of trusting the first 202.
func TestByokLeaseDeleteWaitsForConfirmedAbsence(t *testing.T) {
	const id = "l0000000000000000000000000000008"
	var gets int
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, "deleting", nil, false))
		default:
			gets++
			if gets < 2 {
				fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, "deleting", nil, false))
				return
			}
			fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, "deleted", nil, true))
		}
	})
	r := &byokLeaseResource{client: c}
	sch := schemaFor(t, r)
	state := stateFor(t, sch, leaseStateModel(id, "running"))
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("delete: %v", resp.Diagnostics)
	}
	if gets < 2 {
		t.Fatalf("destroy returned without polling for confirmed absence (gets=%d)", gets)
	}
}

// TestByokLeaseCreatePersistsTerminalLease pins M17 and the partial-apply rule:
// a lease the POST created stays in state even when it ends failed or
// needs_attention. Dropping it would let the next apply mint a fresh token and
// create a second billable lease.
func TestByokLeaseCreatePersistsTerminalLease(t *testing.T) {
	const id = "l0000000000000000000000000000009"
	const sentinel = "lffffffffffffffffffffffffffffffff"
	serverID := "srv-99"
	var reads int
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/public/catalog/providers":
			w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
			fmt.Fprint(w, `{"data":[]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/byok/leases":
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, "provisioning", &serverID, false))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/byok/leases/"+id:
			reads++
			state := "provisioning"
			if reads > 1 {
				state = "failed"
			}
			fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, state, &serverID, false))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	})
	r := &byokLeaseResource{client: c}
	sch := schemaFor(t, r)
	model := byokLeaseModel{
		ID: types.StringValue(sentinel), CreationToken: types.StringValue("6424e436-5c0d-4c65-840f-40388e78c572"),
		CredentialID: types.StringValue("aaaaaaaa-1111-1111-1111-111111111111"),
		PlanID:       types.StringValue("cx22"), Region: types.StringValue("fsn1"),
		ImageID: types.StringValue("ubuntu-24.04"), TTLSeconds: types.Int64Value(900),
		MaxUSD: types.StringValue("1.00"), Hostname: types.StringNull(),
		SSHKeys: types.ListNull(types.StringType), Labels: types.MapNull(types.StringType),
		byokAccessModel: byokAccessModel{SSHPublicKeys: types.ListNull(types.StringType), Password: types.StringValue("abcdefghijklmnopqrstuvwx")},
	}
	resp := resource.CreateResponse{State: stateFor(t, sch, model)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a terminal create was reported as success")
	}
	if !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "failed") {
		t.Fatalf("error must name the terminal state: %q", resp.Diagnostics.Errors()[0].Detail())
	}
	var persisted byokLeaseModel
	if diags := resp.State.Get(context.Background(), &persisted); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if persisted.ID.ValueString() != id || persisted.State.ValueString() != "failed" {
		t.Fatalf("the accepted terminal lease was not kept in state: id=%q state=%q (sentinel %q)",
			persisted.ID.ValueString(), persisted.State.ValueString(), sentinel)
	}
}

// TestByokLeaseDeleteKeepsLiveLeaseOn404 pins the Delete half of TF-2/TF-14: a
// destroy that cannot see a lease it last saw live must fail, not report success.
func TestByokLeaseDeleteKeepsLiveLeaseOn404(t *testing.T) {
	const id = "l000000000000000000000000000000b"
	for _, lastState := range []string{"running", "failed", "needs_attention"} {
		t.Run(lastState, func(t *testing.T) {
			c := unitClient(t, func(w http.ResponseWriter, r *http.Request) { notFoundEnvelope(w) })
			r := &byokLeaseResource{client: c}
			sch := schemaFor(t, r)
			state := stateFor(t, sch, leaseStateModel(id, lastState))
			resp := resource.DeleteResponse{State: state}
			r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("destroy reported success for an invisible live lease")
			}
			detail := resp.Diagnostics.Errors()[0].Detail()
			if !strings.Contains(detail, "lineage") || !strings.Contains(detail, "terraform state rm") {
				t.Fatalf("error must explain lineage and the way out: %q", detail)
			}
		})
	}
}
