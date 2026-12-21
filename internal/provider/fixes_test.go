package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

// unitClient serves one handler through the signed client without needing the
// terraform CLI. Wire-level signing is covered in internal/client.
func unitClient(t *testing.T, handler http.HandlerFunc) *client.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	c, err := client.New(server.URL, "unit-key", "unit-secret")
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return c
}

// nullState builds the empty state the framework hands to ImportState.
func nullState(t *testing.T, sch schema.Schema) tfsdk.State {
	t.Helper()
	return tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(context.Background()), nil)}
}

func planFor(t *testing.T, sch schema.Schema, model any) tfsdk.Plan {
	t.Helper()
	state := stateFor(t, sch, model)
	return tfsdk.Plan{Schema: sch, Raw: state.Raw}
}

func schemaFor(t *testing.T, r resource.Resource) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

func stateFor(t *testing.T, sch schema.Schema, model any) tfsdk.State {
	t.Helper()
	state := tfsdk.State{Schema: sch}
	if diags := state.Set(context.Background(), model); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	return state
}

// byokLeasePayload renders a complete ByokLease as api/openapi.yaml requires it.
// serverID nil means the API records no provider server for the row.
func byokLeasePayload(id, state string, serverID *string, confirmed bool) string {
	return byokLeasePayloadCeiling(id, state, serverID, confirmed, "1.00")
}

// byokLeasePayloadCeiling is byokLeasePayload with the reservation ceiling the
// API reports as reserve.maxUsd. A replacement lease can carry a different one.
func byokLeasePayloadCeiling(id, state string, serverID *string, confirmed bool, ceiling string) string {
	server := "null"
	if serverID != nil {
		server = fmt.Sprintf("%q", *serverID)
	}
	ipv4, ipv6 := "null", "null"
	if state == "running" {
		ipv4 = `"192.0.2.2"`
		ipv6 = `"2001:db8::2"`
	}
	return fmt.Sprintf(`{"id":%q,"state":%q,"provider":"hetzner","credentialId":"aaaaaaaa-1111-1111-1111-111111111111","planId":"cx22","planSlug":"cx22","region":"fsn1","imageId":"42","imageSlug":"ubuntu-24.04","credentialMode":"ssh_key","labels":{"env":"test"},"serverId":%s,"ipv4":%s,"ipv6":%s,"keyId":"key-1","createdAt":"2026-12-08T00:00:00Z","expiresAt":"2026-12-08T01:00:00Z","deleteRequestedAt":null,"deletedAt":null,"absenceConfirmed":%t,"reserve":{"currency":"USD","hourlyUsd":"0.0120","reservedUsd":"0.0120","maxUsd":%q,"consumedUsd":null},"lastError":null}`,
		id, state, server, ipv4, ipv6, confirmed, ceiling)
}

func int64Ptr(v int64) *int64 { return &v }

func notFoundEnvelope(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	fmt.Fprint(w, `{"errors":[{"code":"not_found","detail":"Resource not found"}]}`)
}

// TestServerReadRemovesStateOn404 pins the DECISIONS §3 item: a managed server
// that the API reports 404 for must leave Terraform state instead of failing
// every later plan with "Could not read PoolFuse server".
func TestServerReadRemovesStateOn404(t *testing.T) {
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/resources/server-1" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		notFoundEnvelope(w)
	})
	r := &serverResource{client: c}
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
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("404 on read became a hard error: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Fatal("a 404 did not remove the resource from state")
	}
	warned := false
	for _, d := range resp.Diagnostics {
		if d.Severity() == diag.SeverityWarning && strings.Contains(d.Summary(), "removed from state") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("a 404 removal produced no warning: %v", resp.Diagnostics)
	}
}

// TestServerReadKeepsStateOnOtherErrors pins that only a proven 404 removes the
// resource: a 500 must not silently drop a server that may exist and bill.
func TestServerReadKeepsStateOnOtherErrors(t *testing.T) {
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"errors":[{"code":"internal_error","detail":"boom"}]}`)
	})
	r := &serverResource{client: c}
	sch := schemaFor(t, r)
	state := stateFor(t, sch, serverModel{
		ID: types.StringValue("server-1"), SSHKeyIDs: types.SetNull(types.StringType),
		Labels: types.MapNull(types.StringType),
	})
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a 500 on read was reported as success")
	}
	if resp.State.Raw.IsNull() {
		t.Fatal("a 500 removed the resource from state")
	}
}

// TestByokServerLabelChangeUpdatesInPlace pins that a label-only change goes
// through POST /v1/byok/servers/{id}/labels and never recreates the server.
func TestByokServerLabelChangeUpdatesInPlace(t *testing.T) {
	const id = "ssssssss-1111-1111-1111-111111111111"
	var creates, labelPosts int
	c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/byok/servers":
			creates++
			t.Error("a label change created a new BYOK server")
		case r.Method == http.MethodPost && r.URL.Path == "/v1/byok/servers/"+id+"/labels":
			labelPosts++
			var body struct {
				Labels map[string]string `json:"labels"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("label body: %v", err)
			}
			if body.Labels["env"] != "prod" {
				t.Errorf("labels = %v", body.Labels)
			}
			// serverMetadata() shape from src/modules/byok/routes.ts, with the
			// OAS-required createdAt and nullable instance.
			fmt.Fprintf(w, `{"data":{"id":%q,"credentialId":"cred","hostname":"host","region":"fsn1","planId":"cx22","imageId":"ubuntu-24.04","phase":"running","action":"","operationId":"op","createdAt":1700000000000,"labels":{"env":"prod"},"instance":null}}`, id)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/byok/servers/"+id:
			fmt.Fprintf(w, `{"data":{"id":%q,"credentialId":"cred","hostname":"host","region":"fsn1","planId":"cx22","imageId":"ubuntu-24.04","phase":"running","action":"","operationId":"op","createdAt":1700000000000,"labels":{"env":"dev"},"instance":null}}`, id)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})
	r := &byokServerResource{client: c}
	sch := schemaFor(t, r)
	plan := stateFor(t, sch, byokServerModel{
		ID: types.StringValue(id), CredentialID: types.StringValue("cred"),
		Hostname: types.StringValue("host"), Region: types.StringValue("fsn1"),
		PlanID: types.StringValue("cx22"), ImageID: types.StringValue("ubuntu-24.04"),
		DesiredPower:    types.StringValue("running"),
		VolumeIDs:       types.ListNull(types.StringType),
		byokAccessModel: byokAccessModel{SSHPublicKeys: types.ListNull(types.StringType), Password: types.StringNull()},
		Labels:          types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringValue("prod")}),
	})
	state := stateFor(t, sch, byokServerModel{
		ID: types.StringValue(id), CredentialID: types.StringValue("cred"),
		Hostname: types.StringValue("host"), Region: types.StringValue("fsn1"),
		PlanID: types.StringValue("cx22"), ImageID: types.StringValue("ubuntu-24.04"),
		DesiredPower:    types.StringValue("running"),
		VolumeIDs:       types.ListNull(types.StringType),
		byokAccessModel: byokAccessModel{SSHPublicKeys: types.ListNull(types.StringType), Password: types.StringNull()},
		Labels:          types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringValue("dev")}),
	})
	resp := resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{Plan: tfsdk.Plan{Schema: sch, Raw: plan.Raw}, State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("label update: %v", resp.Diagnostics)
	}
	if creates != 0 || labelPosts != 1 {
		t.Fatalf("creates = %d, label updates = %d", creates, labelPosts)
	}
	var updated byokServerModel
	if diags := resp.State.Get(context.Background(), &updated); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	var labels map[string]string
	if diags := updated.Labels.ElementsAs(context.Background(), &labels, false); diags.HasError() {
		t.Fatalf("labels: %v", diags)
	}
	if labels["env"] != "prod" {
		t.Fatalf("state labels = %v", labels)
	}
}

// TestByokLeaseReadWarnsOnHaltedStates pins the DECISIONS §3 warning for
// overdue/needs_attention leases.
func TestByokLeaseReadWarnsOnHaltedStates(t *testing.T) {
	for _, state := range []string{"overdue", "needs_attention"} {
		t.Run(state, func(t *testing.T) {
			const id = "l0000000000000000000000000000002"
			c := unitClient(t, func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"lease":{"id":%q,"state":%q,"provider":"hetzner","planId":"cx22","region":"fsn1","imageId":"ubuntu-24.04","planSlug":"cx22","imageSlug":"ubuntu-24.04","absenceConfirmed":false,"reserve":{"hourlyUsd":"0.0120","reservedUsd":"0.0120","consumedUsd":null}}}`, id, state)
			})
			r := &byokLeaseResource{client: c}
			sch := schemaFor(t, r)
			stateValue := stateFor(t, sch, byokLeaseModel{
				ID: types.StringValue(id), TTLSeconds: types.Int64Null(),
				byokAccessModel: byokAccessModel{SSHPublicKeys: types.ListNull(types.StringType), Password: types.StringNull()},
				CredentialID:    types.StringNull(), PlanID: types.StringNull(),
				Region: types.StringNull(), ImageID: types.StringNull(),
				MaxUSD: types.StringNull(), Hostname: types.StringNull(),
				SSHKeys: types.ListNull(types.StringType), Labels: types.MapNull(types.StringType),
			})
			resp := resource.ReadResponse{State: stateValue}
			r.Read(context.Background(), resource.ReadRequest{State: stateValue}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("read: %v", resp.Diagnostics)
			}
			warnings := 0
			for _, d := range resp.Diagnostics {
				if d.Severity() == diag.SeverityWarning {
					warnings++
				}
			}
			if warnings == 0 {
				t.Fatalf("%s lease produced no warning: %v", state, resp.Diagnostics)
			}
		})
	}
}

// TestByokServerLabelsAreUpdatableInPlace pins the schema half of the label fix:
// with a replace plan modifier restored, a label-only change would destroy and
// recreate a running server. The full plan is also checked by the TF_ACC step in
// TestAccByokLifecycle, which needs the terraform CLI.
func TestByokServerLabelsAreUpdatableInPlace(t *testing.T) {
	sch := schemaFor(t, &byokServerResource{})
	attribute, ok := sch.Attributes["labels"].(schema.MapAttribute)
	if !ok {
		t.Fatalf("labels is %T", sch.Attributes["labels"])
	}
	if len(attribute.PlanModifiers) != 0 {
		t.Fatalf("labels carries %d plan modifiers; a map modifier here recreates the server", len(attribute.PlanModifiers))
	}
}

// TestByokServerLabelsHaveACountValidator pins TF-18: the API caps labels at 10
// and answers bad_request at apply time, so the plan must refuse an 11th.
func TestByokServerLabelsHaveACountValidator(t *testing.T) {
	sch := schemaFor(t, &byokServerResource{})
	attribute, ok := sch.Attributes["labels"].(schema.MapAttribute)
	if !ok {
		t.Fatalf("labels is %T", sch.Attributes["labels"])
	}
	if len(attribute.Validators) == 0 {
		t.Fatal("labels has no validator, so an 11th label reaches the API")
	}
	var resp validator.MapResponse
	eleven := make(map[string]attr.Value, 11)
	for i := 0; i < 11; i++ {
		eleven[fmt.Sprintf("k%d", i)] = types.StringValue("v")
	}
	for _, v := range attribute.Validators {
		v.ValidateMap(context.Background(), validator.MapRequest{
			Path: path.Root("labels"), ConfigValue: types.MapValueMust(types.StringType, eleven),
		}, &resp)
	}
	if !resp.Diagnostics.HasError() {
		t.Fatal("11 labels passed validation")
	}
}
