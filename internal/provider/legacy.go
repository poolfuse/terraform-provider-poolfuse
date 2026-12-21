package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Legacy monovps_* registrations (DECISIONS.md §0.2). The provider type is
// PoolFuse, so every resource and data source is named "poolfuse_<suffix>".
// Configurations, state files and runbooks written before the rename still
// address "monovps_<suffix>", so each implementation is registered a second
// time under that legacy name. The wrapper owns one implementation instance and
// delegates every call to it, so the two addresses share one code path, one
// schema and one set of acceptance tests. This mirrors how the framework
// configures a resource: Configure stores the API client on the instance the
// later Create/Read/Update/Delete calls run on, so the wrapper must keep that
// one instance rather than build a new one per call.
//
// The framework calls an optional interface (Configure, ModifyPlan,
// ConfigValidators, ValidateConfig, ImportState) only on a wrapper that
// declares it, so the wrapper advertises exactly the interfaces its
// implementation has.

// legacyName maps a canonical poolfuse_* name onto its monovps_* alias.
func legacyName(canonical string) string {
	if len(canonical) > len(providerTypeName) && canonical[:len(providerTypeName)+1] == providerTypeName+"_" {
		return legacyProviderAlias + canonical[len(providerTypeName):]
	}
	return legacyProviderAlias + "_" + canonical
}

// legacyCore holds the configured implementation and advertises the legacy
// name.
type legacyCore struct {
	name  string
	inner resource.Resource
}

func (r *legacyCore) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = r.name
}

func (r *legacyCore) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	r.inner.Schema(ctx, req, resp)
}

func (r *legacyCore) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.inner.Create(ctx, req, resp)
}

func (r *legacyCore) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	r.inner.Read(ctx, req, resp)
}

func (r *legacyCore) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.inner.Update(ctx, req, resp)
}

func (r *legacyCore) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	r.inner.Delete(ctx, req, resp)
}

// Wrapper shapes, one per combination of optional interfaces the provider's
// resources implement. A repository test asserts every registered resource
// finds its shape here, so adding an interface to an implementation without
// adding a shape fails the build instead of silently dropping the interface.
type (
	legacyShapeConfigurePlanImport      struct{ *legacyCore }
	legacyShapeConfigurePlanValidImport struct{ *legacyCore }
	legacyShapeConfigurePlan            struct{ *legacyCore }
)

func (r *legacyShapeConfigurePlan) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.inner.(resource.ResourceWithConfigure).Configure(ctx, req, resp)
}

func (r *legacyShapeConfigurePlan) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	r.inner.(resource.ResourceWithModifyPlan).ModifyPlan(ctx, req, resp)
}

func (r *legacyShapeConfigurePlanImport) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.inner.(resource.ResourceWithConfigure).Configure(ctx, req, resp)
}

func (r *legacyShapeConfigurePlanImport) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	r.inner.(resource.ResourceWithModifyPlan).ModifyPlan(ctx, req, resp)
}

func (r *legacyShapeConfigurePlanImport) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	r.inner.(resource.ResourceWithImportState).ImportState(ctx, req, resp)
}

func (r *legacyShapeConfigurePlanValidImport) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.inner.(resource.ResourceWithConfigure).Configure(ctx, req, resp)
}

func (r *legacyShapeConfigurePlanValidImport) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	r.inner.(resource.ResourceWithModifyPlan).ModifyPlan(ctx, req, resp)
}

func (r *legacyShapeConfigurePlanValidImport) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	r.inner.(resource.ResourceWithValidateConfig).ValidateConfig(ctx, req, resp)
}

func (r *legacyShapeConfigurePlanValidImport) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	r.inner.(resource.ResourceWithImportState).ImportState(ctx, req, resp)
}

// legacyDataSourceCore mirrors legacyCore for data sources.
type legacyDataSourceCore struct {
	name  string
	inner datasource.DataSource
}

func (d *legacyDataSourceCore) Metadata(_ context.Context, _ datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = d.name
}

func (d *legacyDataSourceCore) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	d.inner.Schema(ctx, req, resp)
}

func (d *legacyDataSourceCore) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	d.inner.Read(ctx, req, resp)
}

type legacyDataSourceConfigured struct{ *legacyDataSourceCore }

func (d *legacyDataSourceConfigured) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.inner.(datasource.DataSourceWithConfigure).Configure(ctx, req, resp)
}

// withLegacyResources returns the canonical factories followed by one legacy
// factory per canonical resource.
func withLegacyResources(factories []func() resource.Resource) []func() resource.Resource {
	out := append([]func() resource.Resource(nil), factories...)
	for _, factory := range factories {
		impl := factory()
		core := &legacyCore{name: legacyName(metadataTypeName(impl)), inner: impl}
		_, configure := impl.(resource.ResourceWithConfigure)
		_, plan := impl.(resource.ResourceWithModifyPlan)
		_, validate := impl.(resource.ResourceWithValidateConfig)
		_, importable := impl.(resource.ResourceWithImportState)
		_, validators := impl.(resource.ResourceWithConfigValidators)
		if validators {
			panic("provider: " + core.name + " needs a legacy wrapper shape for ConfigValidators")
		}
		var wrapped func() resource.Resource
		switch {
		case configure && plan && validate && importable:
			wrapped = func() resource.Resource { return &legacyShapeConfigurePlanValidImport{legacyCore: core} }
		case configure && plan && importable:
			wrapped = func() resource.Resource { return &legacyShapeConfigurePlanImport{legacyCore: core} }
		case configure && plan && !validate && !importable:
			wrapped = func() resource.Resource { return &legacyShapeConfigurePlan{legacyCore: core} }
		case !configure && !plan && !validate && !importable:
			wrapped = func() resource.Resource { return core }
		default:
			panic("provider: " + core.name + " has an unsupported optional-interface combination for the monovps_* alias")
		}
		out = append(out, wrapped)
	}
	return out
}

func withLegacyDataSources(factories []func() datasource.DataSource) []func() datasource.DataSource {
	out := append([]func() datasource.DataSource(nil), factories...)
	for _, factory := range factories {
		impl := factory()
		core := &legacyDataSourceCore{name: legacyName(dataSourceMetadataTypeName(impl)), inner: impl}
		_, configure := impl.(datasource.DataSourceWithConfigure)
		_, validate := impl.(datasource.DataSourceWithValidateConfig)
		_, validators := impl.(datasource.DataSourceWithConfigValidators)
		if validate || validators {
			panic("provider: " + core.name + " needs a legacy wrapper shape for validation")
		}
		var wrapped func() datasource.DataSource
		if configure {
			wrapped = func() datasource.DataSource { return &legacyDataSourceConfigured{legacyDataSourceCore: core} }
		} else {
			wrapped = func() datasource.DataSource { return core }
		}
		out = append(out, wrapped)
	}
	return out
}

// metadataTypeName reports the canonical "<provider>_<suffix>" name an
// implementation advertises when the framework asks with the PoolFuse provider
// type name.
func metadataTypeName(impl resource.Resource) string {
	var resp resource.MetadataResponse
	impl.Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: providerTypeName}, &resp)
	return resp.TypeName
}

func dataSourceMetadataTypeName(impl datasource.DataSource) string {
	var resp datasource.MetadataResponse
	impl.Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: providerTypeName}, &resp)
	return resp.TypeName
}
