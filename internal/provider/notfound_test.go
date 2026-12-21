package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// write404Kind serves the three 404 shapes a provider must tell apart: the real
// resource-not-found envelope (src/errors.ts), the router's identically coded
// "Route not found" miss (src/entrypoints/http-app.ts), and a proxy HTML page.
func write404Kind(w http.ResponseWriter, kind string) {
	switch kind {
	case "html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, "<html><body><h1>404 Not Found</h1></body></html>")
	case "route":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"errors":[{"code":"not_found","detail":"Route not found"}]}`)
	default:
		notFoundEnvelope(w)
	}
}

func managedServerState(t *testing.T) (resource.ReadRequest, resource.ReadResponse) {
	t.Helper()
	r := &serverResource{}
	sch := schemaFor(t, r)
	state := stateFor(t, sch, serverModel{
		ID: types.StringValue("server-1"), Provider: types.StringValue("upstream"),
		Plan: types.StringValue("small"), Location: types.StringValue("global:US:city"),
		Image: types.StringValue("ubuntu:24.04"), Hostname: types.StringValue("test-server"),
		CreationToken: types.StringValue("6424e436-5c0d-4c65-840f-40388e78c572"),
		AcceptQuote:   types.BoolValue(true),
		SSHKeyIDs:     types.SetNull(types.StringType),
		Labels:        types.MapNull(types.StringType),
	})
	return resource.ReadRequest{State: state}, resource.ReadResponse{State: state}
}

func TestManagedServerReadKeepsStateOnUntyped404(t *testing.T) {
	for _, kind := range []string{"html", "route"} {
		t.Run(kind, func(t *testing.T) {
			c := unitClient(t, func(w http.ResponseWriter, _ *http.Request) {
				write404Kind(w, kind)
			})
			r := &serverResource{client: c}
			req, resp := managedServerState(t)
			r.Read(context.Background(), req, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("an untyped 404 was treated as absence")
			}
			if resp.State.Raw.IsNull() {
				t.Fatal("an untyped 404 removed a live server from state")
			}
			if detail := resp.Diagnostics.Errors()[0].Detail(); !strings.Contains(detail, "404") && !strings.Contains(detail, "not_found") {
				t.Fatalf("unhelpful diagnostic: %q", detail)
			}
		})
	}
}

func TestManagedServerDeleteFailsOnUntyped404(t *testing.T) {
	for _, kind := range []string{"html", "route"} {
		t.Run(kind, func(t *testing.T) {
			c := unitClient(t, func(w http.ResponseWriter, _ *http.Request) {
				write404Kind(w, kind)
			})
			r := &serverResource{client: c}
			readReq, readResp := managedServerState(t)
			resp := resource.DeleteResponse{State: readResp.State}
			r.Delete(context.Background(), resource.DeleteRequest{State: readReq.State}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("destroy reported success for an untyped 404")
			}
			if resp.State.Raw.IsNull() {
				t.Fatal("destroy dropped state after an untyped 404")
			}
		})
	}
}

func byokServerState(t *testing.T) (resource.ReadRequest, resource.ReadResponse) {
	t.Helper()
	r := &byokServerResource{}
	sch := schemaFor(t, r)
	state := stateFor(t, sch, byokServerModel{
		ID: types.StringValue(byokTestServerID), CredentialID: types.StringValue(byokRelayID),
		Hostname: types.StringValue("byok-server"), Region: types.StringValue("fsn1"),
		PlanID: types.StringValue("cx23"), ImageID: types.StringValue("ubuntu-24.04"),
		DesiredPower:    types.StringValue("running"),
		VolumeIDs:       types.ListNull(types.StringType),
		Labels:          types.MapNull(types.StringType),
		byokAccessModel: byokAccessModel{SSHPublicKeys: types.ListNull(types.StringType), Password: types.StringNull()},
	})
	return resource.ReadRequest{State: state}, resource.ReadResponse{State: state}
}

func TestByokServerReadKeepsStateOnUntyped404(t *testing.T) {
	for _, kind := range []string{"html", "route"} {
		t.Run(kind, func(t *testing.T) {
			c := unitClient(t, func(w http.ResponseWriter, _ *http.Request) {
				write404Kind(w, kind)
			})
			r := &byokServerResource{client: c}
			req, resp := byokServerState(t)
			r.Read(context.Background(), req, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("an untyped 404 was treated as absence")
			}
			if resp.State.Raw.IsNull() {
				t.Fatal("an untyped 404 removed a live BYOC server from state")
			}
		})
	}
}

func TestByokServerDeleteFailsOnUntyped404(t *testing.T) {
	for _, kind := range []string{"html", "route"} {
		t.Run(kind, func(t *testing.T) {
			c := unitClient(t, func(w http.ResponseWriter, _ *http.Request) {
				write404Kind(w, kind)
			})
			r := &byokServerResource{client: c}
			req, _ := byokServerState(t)
			resp := resource.DeleteResponse{State: req.State}
			r.Delete(context.Background(), resource.DeleteRequest{State: req.State}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("destroy reported success for an untyped 404")
			}
			if resp.State.Raw.IsNull() {
				t.Fatal("destroy dropped state after an untyped 404")
			}
		})
	}
}

func leaseStateForNotFound(t *testing.T) (resource.ReadRequest, resource.ReadResponse) {
	t.Helper()
	r := &byokLeaseResource{}
	sch := schemaFor(t, r)
	state := stateFor(t, sch, leaseStateModel(byokTestLeaseID, "running"))
	return resource.ReadRequest{State: state}, resource.ReadResponse{State: state}
}

func TestByokLeaseReadKeepsStateOnUntyped404(t *testing.T) {
	for _, kind := range []string{"html", "route"} {
		t.Run(kind, func(t *testing.T) {
			c := unitClient(t, func(w http.ResponseWriter, _ *http.Request) {
				write404Kind(w, kind)
			})
			r := &byokLeaseResource{client: c}
			req, resp := leaseStateForNotFound(t)
			r.Read(context.Background(), req, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("an untyped 404 was treated as absence")
			}
			if resp.State.Raw.IsNull() {
				t.Fatal("an untyped 404 removed a live lease from state")
			}
			if detail := resp.Diagnostics.Errors()[0].Detail(); strings.Contains(detail, "lineage") {
				t.Fatalf("an untyped 404 was misreported as a key-lineage problem: %q", detail)
			}
		})
	}
}

func TestByokLeaseDeleteFailsOnUntyped404(t *testing.T) {
	for _, kind := range []string{"html", "route"} {
		t.Run(kind, func(t *testing.T) {
			c := unitClient(t, func(w http.ResponseWriter, _ *http.Request) {
				write404Kind(w, kind)
			})
			r := &byokLeaseResource{client: c}
			req, _ := leaseStateForNotFound(t)
			resp := resource.DeleteResponse{State: req.State}
			r.Delete(context.Background(), resource.DeleteRequest{State: req.State}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("destroy reported success for an untyped 404")
			}
			if resp.State.Raw.IsNull() {
				t.Fatal("destroy dropped state after an untyped 404")
			}
		})
	}
}

// TestByokServerReadRemovesStateOnTyped404 pins the other half: the real envelope
// still removes an absent resource, so the stricter rule did not disable 404
// handling entirely.
func TestByokServerReadRemovesStateOnTyped404(t *testing.T) {
	c := unitClient(t, func(w http.ResponseWriter, _ *http.Request) {
		notFoundEnvelope(w)
	})
	r := &byokServerResource{client: c}
	req, resp := byokServerState(t)
	r.Read(context.Background(), req, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("a typed 404 became an error: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Fatal("a typed 404 did not remove the BYOC server from state")
	}
}

func TestLeaseReadTyped404KeepsLiveLease(t *testing.T) {
	// A lease row is never hard-deleted, so a typed 404 for a running lease is
	// still reported, never removed (lease-routes.ts own-scope lineage).
	c := unitClient(t, func(w http.ResponseWriter, _ *http.Request) {
		notFoundEnvelope(w)
	})
	r := &byokLeaseResource{client: c}
	req, resp := leaseStateForNotFound(t)
	r.Read(context.Background(), req, &resp)
	if !resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
		t.Fatal("a typed 404 for a running lease was not reported in place")
	}
}

func leaseCreateModel(token string) byokLeaseModel {
	return byokLeaseModel{
		CreationToken: types.StringValue(token),
		CredentialID:  types.StringValue(byokRelayID), PlanID: types.StringValue("cx22"),
		Region: types.StringValue("fsn1"), ImageID: types.StringValue("ubuntu-24.04"),
		TTLSeconds: types.Int64Value(900), MaxUSD: types.StringValue("1.00"),
		Hostname: types.StringValue("lease"), SSHKeys: types.ListNull(types.StringType),
		Labels:          types.MapNull(types.StringType),
		byokAccessModel: byokAccessModel{SSHPublicKeys: types.ListNull(types.StringType), Password: types.StringValue("abcdefghijklmnopqrstuvwx")},
	}
}

// TestByokLeaseCreatePersistsAcceptBeforeReadFailure pins that the id from a
// sparse create response is recorded even when the follow-up read fails, and
// that the failure is a warning (no taint) rather than an error.
func TestByokLeaseCreatePersistsAcceptBeforeReadFailure(t *testing.T) {
	const id = "l0000000000000000000000000000004"
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/public/catalog/providers":
			w.Header().Set("Date", "Mon, 08 Dec 2026 00:00:00 GMT")
			fmt.Fprint(w, `{"data":[]}`)
		case "POST /v1/byok/leases":
			fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, "provisioning", nil, false))
		case "GET /v1/byok/leases/" + id:
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	r := &byokLeaseResource{client: c}
	sch := schemaFor(t, r)
	model := leaseCreateModel("6424e436-5c0d-4c65-840f-40388e78c572")
	resp := resource.CreateResponse{State: stateFor(t, sch, model)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("a read failure after the accept became an error: %v", resp.Diagnostics)
	}
	warned := false
	for _, d := range resp.Diagnostics {
		warned = warned || d.Severity() == diag.SeverityWarning
	}
	if !warned {
		t.Fatalf("no warning for the unconfirmed lease: %v", resp.Diagnostics)
	}
	var persisted byokLeaseModel
	if diags := resp.State.Get(context.Background(), &persisted); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if persisted.ID.ValueString() != id {
		t.Fatalf("accepted lease id was not recorded: %q", persisted.ID.ValueString())
	}
}

// TestByokLeaseCreatePersistsTerminalFirstRead pins the same for a lease whose
// first read is already failed: the error is reported and the lease is kept.
func TestByokLeaseCreatePersistsTerminalFirstRead(t *testing.T) {
	const id = "l0000000000000000000000000000005"
	serverID := "srv-failed-9"
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/public/catalog/providers":
			w.Header().Set("Date", "Mon, 08 Dec 2026 00:00:00 GMT")
			fmt.Fprint(w, `{"data":[]}`)
		case "POST /v1/byok/leases":
			fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, "failed", &serverID, false))
		case "GET /v1/byok/leases/" + id:
			fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(id, "failed", &serverID, false))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	r := &byokLeaseResource{client: c}
	sch := schemaFor(t, r)
	model := leaseCreateModel("6424e436-5c0d-4c65-840f-40388e78c572")
	resp := resource.CreateResponse{State: stateFor(t, sch, model)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sch, model)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a terminal lease was reported as a successful create")
	}
	var persisted byokLeaseModel
	if diags := resp.State.Get(context.Background(), &persisted); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if persisted.ID.ValueString() != id || persisted.State.ValueString() != "failed" || persisted.ServerID.ValueString() != serverID {
		t.Fatalf("failed lease was not recorded: id=%q state=%q server=%q",
			persisted.ID.ValueString(), persisted.State.ValueString(), persisted.ServerID.ValueString())
	}
}
