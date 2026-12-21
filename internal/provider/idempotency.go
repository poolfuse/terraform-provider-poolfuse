package provider

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

// idempotencyPayloadMismatch reports the control-plane refusal to replay a
// stored idempotency key with a different body:
//
//	{"errors":[{"code":"conflict","detail":"Idempotency key is already used
//	with a different request payload"}]} (HTTP 409)
//
// src/middleware/request-idempotency.ts. A transport error or
// request_in_progress is different: it means the write may still commit, so the
// caller must keep the same creation token and retry.
func idempotencyPayloadMismatch(err error) bool {
	var api *client.APIError
	if !errors.As(err, &api) || api.Status != http.StatusConflict {
		return false
	}
	if api.Code != "conflict" && api.Code != "api_error" {
		return false
	}
	detail := strings.ToLower(api.Detail)
	return strings.Contains(detail, "different request payload") ||
		strings.Contains(detail, "already used with a different")
}

// creationConflictDetail explains a payload-mismatch 409. When the token was
// generated rather than pinned in HCL, the provider also clears it so the next
// apply names a fresh one instead of replaying the refused key.
func creationConflictDetail(ctx context.Context, err error, pinned bool, private privateState, diags *diag.Diagnostics) string {
	if pinned {
		return err.Error() + ". creation_token is pinned in the configuration and was already used with different inputs: set a fresh creation_token and apply again."
	}
	clearCreationToken(ctx, private, diags)
	return err.Error() + ". The provider cleared its generated creation_token, so the next apply names a fresh one instead of replaying the refused key."
}

func clearCreationToken(ctx context.Context, private privateState, diags *diag.Diagnostics) {
	if !usablePrivate(private) {
		return
	}
	// The framework deletes a private key when it is set to an empty value.
	diags.Append(private.SetKey(ctx, creationTokenPrivateKey, nil)...)
}
