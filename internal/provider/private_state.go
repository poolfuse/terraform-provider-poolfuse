package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// creationTokenPrivateKey is the Terraform private-state key that keeps an
// auto-generated creation token stable across plans and applies. Private state
// is opaque to Terraform, so the token never becomes required HCL.
const creationTokenPrivateKey = "creation_token"

// privateState is the subset of the framework's private-state provider data the
// provider uses. The concrete type lives in an internal framework package, so
// callers pass req.Private / resp.Private through this interface.
type privateState interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
	SetKey(context.Context, string, []byte) diag.Diagnostics
}

// creationToken is the plan-time resolution of a resource's creation token.
//
// Terraform has no durable per-resource storage before the first successful
// apply, so the token can only be made stable from the moment it is persisted
// in private state. The resolution rules are:
//
//   - an explicit creation_token in HCL still wins (backwards compatibility);
//   - otherwise a token already in private state is reused, which makes every
//     replan of a resource use the same idempotency identity;
//   - a token recorded in the visible state is reused when private state was
//     lost (a partial apply can persist state without private data);
//   - a new resource leaves the token unknown at plan time; Create generates it
//     once and stores it in private state;
//   - an imported or older resource without a token keeps none, so importing
//     never plans a replacement; a later create names its own fresh token.
//
// fresh forces a new token for a replacement (whether or not create inputs
// changed): the API replays one resource per token, so reusing a token for a
// replacement would return the object being replaced.
func creationToken(ctx context.Context, configured, planned types.String, private privateState, creating, fresh bool, diags *diag.Diagnostics) types.String {
	if configured.IsUnknown() {
		return types.StringUnknown()
	}
	if !configured.IsNull() && configured.ValueString() != "" {
		storeCreationToken(ctx, private, configured.ValueString(), diags)
		return types.StringValue(configured.ValueString())
	}
	if creating || fresh {
		// Leave the token unknown so the single Create call generates or reuses
		// it exactly once. Terraform hands a null prior state to the create half
		// of a replacement but only carries the private state on the first
		// create, so a concrete token here would differ between the plan and the
		// apply-time plan expansion ("Provider produced inconsistent final
		// plan"). Create (creationTokenForCreate) resolves the stored token.
		if fresh {
			clearCreationToken(ctx, private, diags)
		}
		return types.StringUnknown()
	}
	if token := storedCreationToken(ctx, private, diags); token != "" {
		return types.StringValue(token)
	}
	if !planned.IsNull() && !planned.IsUnknown() && planned.ValueString() != "" {
		// A partial apply can store state without provider private data.
		storeCreationToken(ctx, private, planned.ValueString(), diags)
		return planned
	}
	// An imported resource has no token, and inventing one here would force a
	// replacement only because the provider could not know the original.
	return types.StringNull()
}

// creationTokenForCreate is the apply-time fallback. The plan normally carries a
// token; a direct call (or a replacement that had no token) still gets one.
func creationTokenForCreate(ctx context.Context, planned types.String, private privateState, diags *diag.Diagnostics) types.String {
	if !planned.IsNull() && !planned.IsUnknown() && planned.ValueString() != "" {
		storeCreationToken(ctx, private, planned.ValueString(), diags)
		return types.StringValue(planned.ValueString())
	}
	if token := storedCreationToken(ctx, private, diags); token != "" {
		return types.StringValue(token)
	}
	token := uuid.NewString()
	storeCreationToken(ctx, private, token, diags)
	return types.StringValue(token)
}

func storedCreationToken(ctx context.Context, private privateState, diags *diag.Diagnostics) string {
	if !usablePrivate(private) {
		return ""
	}
	raw, readDiags := private.GetKey(ctx, creationTokenPrivateKey)
	diags.Append(readDiags...)
	var token string
	if err := json.Unmarshal(raw, &token); err != nil || token == "" {
		return ""
	}
	return token
}

func storeCreationToken(ctx context.Context, private privateState, token string, diags *diag.Diagnostics) {
	if !usablePrivate(private) {
		return
	}
	// Terraform stores provider private data as a JSON value per key, so the
	// token is encoded as a JSON string rather than raw bytes.
	raw, err := json.Marshal(token)
	if err != nil {
		diags.AddError("Could not encode the creation token", fmt.Sprintf("Marshal private state: %v", err))
		return
	}
	diags.Append(private.SetKey(ctx, creationTokenPrivateKey, raw)...)
}

// usablePrivate reports whether the framework handed the provider an
// initialised private-state container. Create starts with an empty one and some
// direct callers (unit tests) pass none.
func usablePrivate(private privateState) bool {
	if private == nil {
		return false
	}
	value := reflect.ValueOf(private)
	return !(value.Kind() == reflect.Ptr && value.IsNil())
}

// keepCreationToken reads the token Terraform stored for this resource without
// writing anything, for Read and Delete.
func keepCreationToken(ctx context.Context, state types.String, private privateState, diags *diag.Diagnostics) types.String {
	if !state.IsNull() && !state.IsUnknown() && state.ValueString() != "" {
		return state
	}
	if token := storedCreationToken(ctx, private, diags); token != "" {
		return types.StringValue(token)
	}
	return state
}
