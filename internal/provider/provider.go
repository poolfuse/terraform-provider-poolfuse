package provider

import (
	"context"
	"os"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

// The public provider type name. Resources and data sources are named
// "poolfuse_<suffix>"; the legacy "monovps_<suffix>" registrations in
// legacy.go map onto the same implementations for existing configurations.
const (
	providerTypeName    = "poolfuse"
	legacyProviderAlias = "monovps"

	envAPIURL    = "POOLFUSE_API_URL"
	envAPIKeyID  = "POOLFUSE_API_KEY_ID"
	envAPISecret = "POOLFUSE_API_SECRET"

	// The pre-r10 environment variables are still read when no POOLFUSE_*
	// value is set, so existing CI jobs and shells keep working silently
	// (DECISIONS.md §0.2).
	legacyEnvAPIURL    = "MONOVPS_API_URL"
	legacyEnvAPIKeyID  = "MONOVPS_API_KEY_ID"
	legacyEnvAPISecret = "MONOVPS_API_SECRET"
)

type poolfuseProvider struct {
	version string
}

type config struct {
	URL    types.String `tfsdk:"api_url"`
	KeyID  types.String `tfsdk:"api_key_id"`
	Secret types.String `tfsdk:"api_secret"`
}

func New(version string) func() provider.Provider {
	return func() provider.Provider { return &poolfuseProvider{version: version} }
}

func (p *poolfuseProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = providerTypeName
	resp.Version = p.version
}

func (p *poolfuseProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage PoolFuse servers, SSH keys, and BYOC resources, and browse the catalog. PoolFuse is a product of MonoVPS, LLC.",
		Attributes: map[string]schema.Attribute{
			"api_url":    schema.StringAttribute{Optional: true, Description: "API origin. Defaults to POOLFUSE_API_URL (then MONOVPS_API_URL) or https://api.poolfuse.com."},
			"api_key_id": schema.StringAttribute{Optional: true, Description: "Tenant API key ID. Defaults to POOLFUSE_API_KEY_ID (then MONOVPS_API_KEY_ID)."},
			"api_secret": schema.StringAttribute{Optional: true, Sensitive: true, Description: "Tenant API secret. Defaults to POOLFUSE_API_SECRET (then MONOVPS_API_SECRET)."},
		},
	}
}

func (p *poolfuseProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg config
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg.URL.IsUnknown() || cfg.KeyID.IsUnknown() || cfg.Secret.IsUnknown() {
		resp.Diagnostics.AddError("Unknown provider configuration", "Set the API origin and credential values before planning.")
		return
	}
	origin := useEnv(cfg.URL, envAPIURL, legacyEnvAPIURL)
	if origin == "" {
		origin = client.DefaultURL
	}
	c, err := client.New(origin, useEnv(cfg.KeyID, envAPIKeyID, legacyEnvAPIKeyID), useEnv(cfg.Secret, envAPISecret, legacyEnvAPISecret))
	if err != nil {
		resp.Diagnostics.AddError("Invalid PoolFuse configuration", err.Error())
		return
	}
	resp.ResourceData = c
	resp.DataSourceData = c
}

// useEnv returns the configured value, else the first non-empty environment
// variable in preference order. An explicitly configured value always wins, so
// a POOLFUSE_* variable never overrides HCL.
func useEnv(value types.String, env ...string) string {
	if value.IsNull() {
		return envValue(env...)
	}
	return value.ValueString()
}

func envValue(names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return v
		}
	}
	return ""
}

func (p *poolfuseProvider) Resources(context.Context) []func() resource.Resource {
	resources := []func() resource.Resource{newServer, newSSHKey, newByokCredential, newByokServer, newByokLease}
	return withLegacyResources(resources)
}

func (p *poolfuseProvider) DataSources(context.Context) []func() datasource.DataSource {
	sources := []func() datasource.DataSource{newPlans, newLocations, newImages, newServerLookup, newByokCredentials, newByokPlacement}
	return withLegacyDataSources(sources)
}
