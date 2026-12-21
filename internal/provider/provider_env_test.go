package provider

import (
	"context"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

// configureWithEnv runs Configure with the given HCL attribute values and the
// given environment, and returns the configured API client.
func configureWithEnv(t *testing.T, env map[string]string, config map[string]any) *client.Client {
	t.Helper()
	for _, name := range []string{
		envAPIURL, envAPIKeyID, envAPISecret,
		legacyEnvAPIURL, legacyEnvAPIKeyID, legacyEnvAPISecret,
	} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	for name, value := range env {
		t.Setenv(name, value)
	}
	ctx := context.Background()
	var schemaResp provider.SchemaResponse
	New("test")().Schema(ctx, provider.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("provider schema: %v", schemaResp.Diagnostics)
	}
	// tfsdk.Config is read-only; build the raw value through the typed model the
	// provider schema declares.
	value := tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
		"api_url":    stringValue(config["api_url"]),
		"api_key_id": stringValue(config["api_key_id"]),
		"api_secret": stringValue(config["api_secret"]),
	})
	var resp provider.ConfigureResponse
	New("test")().Configure(ctx, provider.ConfigureRequest{Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: value}}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Configure: %v", resp.Diagnostics)
	}
	c, ok := resp.ResourceData.(*client.Client)
	if !ok || c == nil {
		t.Fatalf("Configure returned no client: %T", resp.ResourceData)
	}
	if other, ok := resp.DataSourceData.(*client.Client); !ok || other != c {
		t.Fatal("data sources received a different client")
	}
	return c
}

func TestConfigurePrefersPoolFuseEnv(t *testing.T) {
	c := configureWithEnv(t, map[string]string{
		envAPIURL:          "https://api.poolfuse.com",
		envAPIKeyID:        "poolfuse-key",
		envAPISecret:       "poolfuse-secret",
		legacyEnvAPIURL:    "https://api.monovps.com",
		legacyEnvAPIKeyID:  "monovps-key",
		legacyEnvAPISecret: "monovps-secret",
	}, map[string]any{})
	origin, keyID := c.Identity()
	if origin != "https://api.poolfuse.com" || keyID != "poolfuse-key" {
		t.Fatalf("client identity = (%q, %q), want the POOLFUSE_* values", origin, keyID)
	}
}

func TestConfigureFallsBackToLegacyEnv(t *testing.T) {
	c := configureWithEnv(t, map[string]string{
		legacyEnvAPIURL:    "https://api.monovps.com",
		legacyEnvAPIKeyID:  "monovps-key",
		legacyEnvAPISecret: "monovps-secret",
	}, map[string]any{})
	origin, keyID := c.Identity()
	if origin != "https://api.monovps.com" || keyID != "monovps-key" {
		t.Fatalf("client identity = (%q, %q), want the MONOVPS_* fallback values", origin, keyID)
	}
}

func TestConfigureUsesDefaultPoolFuseOrigin(t *testing.T) {
	c := configureWithEnv(t, map[string]string{}, map[string]any{})
	origin, _ := c.Identity()
	if client.DefaultURL != "https://api.poolfuse.com" {
		t.Fatalf("client.DefaultURL = %q, want https://api.poolfuse.com", client.DefaultURL)
	}
	if origin != client.DefaultURL {
		t.Fatalf("default origin = %q, want %q", origin, client.DefaultURL)
	}
}

func TestConfigureExplicitValueBeatsBothEnvironments(t *testing.T) {
	c := configureWithEnv(t, map[string]string{
		envAPIURL:          "https://api.poolfuse.com",
		envAPIKeyID:        "poolfuse-key",
		envAPISecret:       "poolfuse-secret",
		legacyEnvAPIURL:    "https://api.monovps.com",
		legacyEnvAPIKeyID:  "monovps-key",
		legacyEnvAPISecret: "monovps-secret",
	}, map[string]any{
		"api_url":    "https://api.example.test",
		"api_key_id": "hcl-key",
		"api_secret": "hcl-secret",
	})
	origin, keyID := c.Identity()
	if origin != "https://api.example.test" || keyID != "hcl-key" {
		t.Fatalf("client identity = (%q, %q), want the configured HCL values", origin, keyID)
	}
}

// TestUseEnvPreferenceOrder pins the lookup order itself, including a blank
// POOLFUSE_* value falling through to the legacy name.
func TestUseEnvPreferenceOrder(t *testing.T) {
	t.Setenv(envAPIKeyID, " ")
	t.Setenv(legacyEnvAPIKeyID, "monovps-key")
	if got := envValue(envAPIKeyID, legacyEnvAPIKeyID); got != "monovps-key" {
		t.Fatalf("envValue = %q, want monovps-key", got)
	}
	t.Setenv(envAPIKeyID, "poolfuse-key")
	if got := envValue(envAPIKeyID, legacyEnvAPIKeyID); got != "poolfuse-key" {
		t.Fatalf("envValue = %q, want poolfuse-key", got)
	}
	if got := envValue("POOLFUSE_UNSET_VARIABLE", "POOLFUSE_ALSO_UNSET"); got != "" {
		t.Fatalf("envValue = %q, want empty", got)
	}
}

func stringValue(v any) tftypes.Value {
	text, ok := v.(string)
	if !ok {
		return tftypes.NewValue(tftypes.String, nil)
	}
	return tftypes.NewValue(tftypes.String, text)
}
