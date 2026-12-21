package provider

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Terraform's native test framework has no import step, so the import contract
// documented in docs/resources/byok_lease.md is pinned here, through the real
// protocol server: the import RPC must adopt the lease by id, and the read that
// follows must recover the placement and the lifetime from the read API. The
// same behaviour is covered for the configured lifecycle by the acceptance suite
// (`go test -run '^TestAcc' ./internal/provider`).

// decodeState flattens a protocol state value into Go values so assertions read
// like the attributes a user sees: strings, numbers, booleans, list elements and
// map entries. Null and unknown values decode to nil.
func decodeState(t *testing.T, typ tftypes.Type, value *tfprotov6.DynamicValue) map[string]any {
	t.Helper()
	objectType, ok := typ.(tftypes.Object)
	if !ok {
		t.Fatalf("state type is %T, want tftypes.Object", typ)
	}
	decoded, err := value.Unmarshal(objectType)
	if err != nil {
		t.Fatalf("decode state: %v", err)
	}
	var fields map[string]tftypes.Value
	if err := decoded.As(&fields); err != nil {
		t.Fatalf("decode state fields: %v", err)
	}
	attributes := make(map[string]any, len(fields))
	for name, field := range fields {
		attributes[name] = decodeValue(t, field)
	}
	return attributes
}

func decodeValue(t *testing.T, value tftypes.Value) any {
	t.Helper()
	if value.IsNull() || !value.IsKnown() {
		return nil
	}
	switch valueType := value.Type(); {
	case valueType.Is(tftypes.String):
		var text string
		if err := value.As(&text); err != nil {
			t.Fatalf("decode string: %v", err)
		}
		return text
	case valueType.Is(tftypes.Number):
		var number *big.Float
		if err := value.As(&number); err != nil {
			t.Fatalf("decode number: %v", err)
		}
		converted, _ := number.Float64()
		return converted
	case valueType.Is(tftypes.Bool):
		var flag bool
		if err := value.As(&flag); err != nil {
			t.Fatalf("decode bool: %v", err)
		}
		return flag
	}
	switch value.Type().(type) {
	case tftypes.List, tftypes.Set, tftypes.Tuple:
		var elements []tftypes.Value
		if err := value.As(&elements); err != nil {
			t.Fatalf("decode collection: %v", err)
		}
		decoded := make([]any, 0, len(elements))
		for _, element := range elements {
			decoded = append(decoded, decodeValue(t, element))
		}
		return decoded
	case tftypes.Map, tftypes.Object:
		var entries map[string]tftypes.Value
		if err := value.As(&entries); err != nil {
			t.Fatalf("decode map: %v", err)
		}
		decoded := make(map[string]any, len(entries))
		for name, entry := range entries {
			decoded[name] = decodeValue(t, entry)
		}
		return decoded
	default:
		return value.String()
	}
}

// TestByokLeaseImport covers the import path of both registered addresses.
func TestByokLeaseImport(t *testing.T) {
	for _, typeName := range []string{"poolfuse_byok_lease", "monovps_byok_lease"} {
		t.Run(typeName, func(t *testing.T) {
			const leaseID = "lease-import-1"
			servers := frameworkCredentialServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/byok/leases/"+leaseID {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"lease":%s}`, byokLeasePayload(leaseID, "running", stringPtr("instance-9"), false))
			}, &atomic.Int32{})

			schemas, err := servers.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
			if err != nil {
				t.Fatalf("schema: %v", err)
			}
			resourceSchema, ok := schemas.ResourceSchemas[typeName]
			if !ok {
				t.Fatalf("%s schema missing", typeName)
			}

			imported, err := servers.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
				TypeName: typeName,
				ID:       leaseID,
			})
			if err != nil {
				t.Fatalf("import: %v", err)
			}
			if len(imported.ImportedResources) != 1 {
				t.Fatalf("import returned %d resources", len(imported.ImportedResources))
			}
			for _, d := range imported.Diagnostics {
				if d.Severity == tfprotov6.DiagnosticSeverityError {
					t.Fatalf("import error: %s: %s", d.Summary, d.Detail)
				}
			}
			state := imported.ImportedResources[0].State
			if state == nil {
				t.Fatal("import returned no state")
			}
			if got := decodeState(t, resourceSchema.ValueType(), state)["id"]; got != leaseID {
				t.Fatalf("imported id = %v, want %s", got, leaseID)
			}

			// Terraform calls Read right after ImportState. The read API returns
			// the resolved placement and the lifetime, so a configuration that
			// names the native ids plans cleanly instead of replacing the lease.
			read, err := servers.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
				TypeName:     typeName,
				CurrentState: state,
			})
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			for _, d := range read.Diagnostics {
				if d.Severity == tfprotov6.DiagnosticSeverityError {
					t.Fatalf("read error: %s: %s", d.Summary, d.Detail)
				}
			}
			attributes := decodeState(t, resourceSchema.ValueType(), read.NewState)
			// Every attribute the lease schema declares, with the value the read
			// payload carries. A new attribute must be asserted here, so an
			// import cannot silently stop recovering something the API returns.
			want := map[string]any{
				"id":            leaseID,
				"state":         "running",
				"provider_key":  "hetzner",
				"server_id":     "instance-9",
				"ipv4":          "192.0.2.2",
				"ipv6":          "2001:db8::2",
				"expires_at":    "2026-12-08T01:00:00Z",
				"plan_id":       "cx22",
				"plan_slug":     "cx22",
				"image_id":      "42",
				"image_slug":    "ubuntu-24.04",
				"region":        "fsn1",
				"credential_id": "aaaaaaaa-1111-1111-1111-111111111111",
				"ttl_seconds":   float64(3600), // createdAt..expiresAt in the read payload
				"max_usd":       "1.00",        // reserve.maxUsd: what the lease was created with
				"labels":        map[string]any{"env": "test"},
				// A running lease is not absent, and nothing was consumed.
				"absence_confirmed": false,
				"hourly_usd":        "0.0120",
				"reserved_usd":      "0.0120",
				"consumed_usd":      nil,
				// Create-only inputs the read API cannot return stay unset.
				"creation_token":  nil,
				"hostname":        nil,
				"user_data":       nil,
				"ssh_public_keys": nil,
				"ssh_keys":        nil,
				"password":        nil,
				// Configuration-only spellings: the read returns the canonical
				// spelling, so an imported lease tracks only that.
				"cloud":       nil,
				"pool":        nil,
				"name":        nil,
				"server_type": nil,
				"size":        nil,
				"plan":        nil,
				"image":       nil,
				"location":    nil,
				"ttl":         nil,
			}
			for name := range attributes {
				if _, pinned := want[name]; !pinned {
					t.Errorf("attribute %q is not pinned by this import test; assert the value the read API gives it", name)
				}
			}
			for name, expected := range want {
				got, ok := attributes[name]
				if !ok {
					t.Errorf("%s is missing from the imported state", name)
					continue
				}
				if !reflect.DeepEqual(got, expected) {
					t.Errorf("%s = %#v, want %#v", name, got, expected)
				}
			}
		})
	}
}

// TestByokLeaseImportInvisibleLease pins the property behind own-scope keys: a
// lease the configured API key cannot see cannot be imported. Import knows only
// the ID, so a 404 must fail loudly instead of adopting an empty resource over a
// lease that is running to its TTL.
func TestByokLeaseImportInvisibleLease(t *testing.T) {
	const leaseID = "lease-import-unknown"
	servers := frameworkCredentialServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/byok/leases/"+leaseID {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		notFoundEnvelope(w)
	}, &atomic.Int32{})

	imported, err := servers.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "poolfuse_byok_lease",
		ID:       leaseID,
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if len(imported.ImportedResources) != 1 || imported.ImportedResources[0].State == nil {
		t.Fatalf("import returned %d resources", len(imported.ImportedResources))
	}
	// Terraform reads the imported resource immediately; the read is where the
	// 404 surfaces.
	read, err := servers.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName:     "poolfuse_byok_lease",
		CurrentState: imported.ImportedResources[0].State,
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	reported := false
	for _, d := range read.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError && strings.Contains(d.Summary, "Could not import BYOC lease") {
			reported = true
		}
	}
	if !reported {
		t.Fatalf("importing a lease the key cannot see was not reported: %v", read.Diagnostics)
	}
}

// TestByokLeaseImportPassthrough pins the RPC contract exactly: import sets the
// id and nothing else, so a future read cannot be replaced by an import that
// guesses attributes.
func TestByokLeaseImportPassthrough(t *testing.T) {
	servers := leaseSchemaServer(t)
	imported, err := servers.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "poolfuse_byok_lease",
		ID:       "lease-import-2",
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	for _, d := range imported.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("import error: %s: %s", d.Summary, d.Detail)
		}
	}
	if len(imported.ImportedResources) != 1 || imported.ImportedResources[0].State == nil {
		t.Fatalf("import returned %d resources", len(imported.ImportedResources))
	}
	schemas, err := servers.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	attributes := decodeState(t, schemas.ResourceSchemas["poolfuse_byok_lease"].ValueType(), imported.ImportedResources[0].State)
	for name, value := range attributes {
		switch name {
		case "id":
			if value != "lease-import-2" {
				t.Errorf("id = %v", value)
			}
		default:
			if value != nil {
				t.Errorf("import set %s = %v; only id may be set", name, value)
			}
		}
	}
}

func stringPtr(value string) *string { return &value }
