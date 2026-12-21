package provider

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

// credentialSelectors are the three ways a BYOC resource may name its
// connection. credential_id pins one; cloud and pool resolve a connection from
// the tenant's validated connections (GET /v1/byok/credentials, api/openapi.yaml).
type credentialSelectors struct {
	CredentialID string
	Cloud        string
	Pool         string
}

func selectorsSet(s credentialSelectors) bool {
	return s.CredentialID != "" || s.Cloud != "" || s.Pool != ""
}

// credentialMatchError explains why a cloud/pool selection did not name exactly
// one connection. ambiguous is false when nothing matched, which the planner
// downgrades to a warning because a connection can be created in the same apply.
type credentialMatchError struct {
	selectors credentialSelectors
	ambiguous bool
	detail    string
}

func (e *credentialMatchError) Error() string { return e.detail }

// resolveCredential returns the single connection a selector combination names.
// It never chooses between several candidates: an ambiguous match is an error
// that lists the candidates so the operator can pin one.
func resolveCredential(ctx context.Context, c *client.Client, s credentialSelectors) (string, error) {
	if s.CredentialID != "" && s.Cloud == "" && s.Pool == "" {
		return s.CredentialID, nil
	}
	connections, err := c.ListByokCredentials(ctx)
	if err != nil {
		return "", fmt.Errorf("list BYOC connections: %w", err)
	}
	validated := make([]client.ByokCredential, 0, len(connections))
	for _, connection := range connections {
		if connection.Status == "validated" && connection.ID != "" {
			validated = append(validated, connection)
		}
	}
	if s.CredentialID != "" {
		for _, connection := range validated {
			if connection.ID != s.CredentialID {
				continue
			}
			if s.Cloud != "" && connection.ProviderKey != s.Cloud {
				return "", fmt.Errorf("credential_id %s is a %s connection, but cloud = %q was also set; remove one of them", connection.ID, connection.ProviderKey, s.Cloud)
			}
			if s.Pool != "" && connection.Label != s.Pool {
				return "", fmt.Errorf("credential_id %s has label %q, but pool = %q was also set; remove one of them", connection.ID, connection.Label, s.Pool)
			}
			return connection.ID, nil
		}
		// The pinned ID is authoritative even when the list is momentarily stale;
		// the API validates it on the write.
		return s.CredentialID, nil
	}
	matches := make([]client.ByokCredential, 0, len(validated))
	for _, connection := range validated {
		if s.Cloud != "" && connection.ProviderKey != s.Cloud {
			continue
		}
		if s.Pool != "" && connection.Label != s.Pool {
			continue
		}
		matches = append(matches, connection)
	}
	switch len(matches) {
	case 1:
		return matches[0].ID, nil
	case 0:
		return "", &credentialMatchError{
			selectors: s,
			detail: fmt.Sprintf("No validated BYOC connection matches %s. %s. Connect that account with poolfuse_byok_credential, or set credential_id.",
				selectorDescription(s), availableConnections(validated)),
		}
	default:
		return "", &credentialMatchError{
			selectors: s,
			ambiguous: true,
			detail: fmt.Sprintf("Multiple connections match %s: %s. Set credential_id, or add pool = \"<connection label>\" to choose one. The provider never picks a connection silently.",
				selectorDescription(s), candidateList(matches)),
		}
	}
}

func selectorDescription(s credentialSelectors) string {
	parts := make([]string, 0, 2)
	if s.Cloud != "" {
		parts = append(parts, fmt.Sprintf("cloud = %q", s.Cloud))
	}
	if s.Pool != "" {
		parts = append(parts, fmt.Sprintf("pool = %q", s.Pool))
	}
	if len(parts) == 0 {
		return "the configured selectors"
	}
	return strings.Join(parts, " and ")
}

func candidateList(connections []client.ByokCredential) string {
	rows := make([]string, 0, len(connections))
	sorted := append([]client.ByokCredential(nil), connections...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].ProviderKey != sorted[j].ProviderKey {
			return sorted[i].ProviderKey < sorted[j].ProviderKey
		}
		if sorted[i].Label != sorted[j].Label {
			return sorted[i].Label < sorted[j].Label
		}
		return sorted[i].ID < sorted[j].ID
	})
	for _, connection := range sorted {
		rows = append(rows, fmt.Sprintf("%s (provider %s, label %q)", connection.ID, connection.ProviderKey, connection.Label))
	}
	return strings.Join(rows, "; ")
}

func availableConnections(validated []client.ByokCredential) string {
	if len(validated) == 0 {
		return "No BYOC connection is validated yet"
	}
	return "Validated connections: " + candidateList(validated)
}

// planCredentialID normalizes the planned credential_id from the configured
// selectors and reports whether the plan may continue. With several matching
// connections the plan fails; with none it warns and defers to apply, because
// poolfuse_byok_credential in the same apply has not been created yet when the
// resource is planned. A credential_id that is only known after apply is kept as
// unknown rather than mistaken for an unset selector.
func planCredentialID(ctx context.Context, c *client.Client, planned types.String, planSet bool, configured credentialSelectors, idConfigured, filtersConfigured, creating bool, diags *diag.Diagnostics) (types.String, bool) {
	if !idConfigured && !filtersConfigured {
		if creating && !planSet {
			diags.AddAttributeError(path.Root("credential_id"),
				"BYOC connection required",
				"Set credential_id, cloud = \"<provider>\" (for the only validated connection on that cloud), or pool = \"<connection label>\".")
			return planned, false
		}
		return planned, true
	}
	if !filtersConfigured {
		// A pinned credential_id is authoritative; it may be unknown until apply.
		return planned, true
	}
	resolved, err := resolveCredential(ctx, c, configured)
	if err == nil {
		return types.StringValue(resolved), true
	}
	var match *credentialMatchError
	if errors.As(err, &match) && !match.ambiguous && creating {
		diags.AddAttributeWarning(selectorPath(match.selectors), "BYOC connection not resolved yet",
			match.detail+" The provider resolves it again during apply.")
		return types.StringUnknown(), true
	}
	diags.AddAttributeError(selectorPath(selectorsOf(err, configured)), "Could not resolve the BYOC connection", err.Error())
	return planned, false
}

// applyCredentialID resolves the credential at apply time, where a connection
// created in the same apply now exists. An empty or ambiguous match is an error.
func applyCredentialID(ctx context.Context, c *client.Client, s credentialSelectors) (string, error) {
	if !selectorsSet(s) {
		return "", errors.New("set credential_id, cloud, or pool to name the BYOC connection")
	}
	return resolveCredential(ctx, c, s)
}

func selectorsOf(err error, fallback credentialSelectors) credentialSelectors {
	var match *credentialMatchError
	if errors.As(err, &match) {
		return match.selectors
	}
	return fallback
}

func selectorPath(s credentialSelectors) path.Path {
	if s.Pool != "" {
		return path.Root("pool")
	}
	if s.Cloud != "" {
		return path.Root("cloud")
	}
	return path.Root("credential_id")
}
