package provider

import (
	"context"
	"encoding/json"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

type byokCredentialsSource struct{ client *client.Client }

type byokCredentialResult struct {
	ID          string `tfsdk:"id"`
	ProviderKey string `tfsdk:"provider_key"`
	Label       string `tfsdk:"label"`
	Kind        string `tfsdk:"kind"`
	Status      string `tfsdk:"status"`
	ValidatedAt *int64 `tfsdk:"validated_at"`
	CreatedAt   *int64 `tfsdk:"created_at"`
}

func newByokCredentials() datasource.DataSource { return &byokCredentialsSource{} }

func (d *byokCredentialsSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_byok_credentials"
}

func (d *byokCredentialsSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configuredClient(req.ProviderData, &resp.Diagnostics)
}

func (d *byokCredentialsSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "List metadata for customer provider connections.",
		Attributes: map[string]schema.Attribute{
			"id": text("Identifier for the credential list."),
			"credentials": schema.ListNestedAttribute{
				Computed: true, Description: "Customer provider connection metadata.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id": text("Connection ID."), "provider_key": text("Upstream provider key."),
					"label": text("Connection label."), "kind": text("Connection kind."),
					"status":       text("Connection validation status."),
					"validated_at": integer("Unix timestamp of the most recent validation, as returned by the API."),
					"created_at":   integer("Unix timestamp of connection creation, as returned by the API."),
				}},
			},
		},
	}
}

func (d *byokCredentialsSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	connections, err := d.client.ListByokCredentials(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Could not list BYOC credentials", err.Error())
		return
	}
	rows := make([]byokCredentialResult, 0, len(connections))
	for _, v := range connections {
		kind := v.Kind
		if kind == "" {
			kind = "custodial"
		}
		rows = append(rows, byokCredentialResult{
			ID: v.ID, ProviderKey: v.ProviderKey, Label: v.Label, Kind: kind,
			Status: v.Status, ValidatedAt: v.ValidatedAt, CreatedAt: v.CreatedAt,
		})
	}
	resp.State.Raw = req.Config.Raw
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), "byok_credentials")...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("credentials"), rows)...)
}

type byokPlacementSource struct{ client *client.Client }

type byokPlacementQuery struct {
	CredentialID  types.String         `tfsdk:"credential_id"`
	CredentialIDs []string             `tfsdk:"credential_ids"`
	Sort          types.String         `tfsdk:"sort"`
	Requirements  byokPlacementFilters `tfsdk:"requirements"`
	ID            types.String         `tfsdk:"id"`
	TopMatch      types.Object         `tfsdk:"top_match"`
	Candidates    types.List           `tfsdk:"candidates"`
}

type byokPlacementFilters struct {
	ImageFamily          types.String `tfsdk:"image_family"`
	Architecture         types.String `tfsdk:"architecture"`
	City                 types.String `tfsdk:"city"`
	CPUTiers             []string     `tfsdk:"cpu_tiers"`
	DiskType             types.String `tfsdk:"disk_type"`
	IPv4Required         *bool        `tfsdk:"ipv4_required"`
	MaxHourlyPriceMicros types.Int64  `tfsdk:"max_hourly_price_micros"`
	MinDiskGiB           types.Int64  `tfsdk:"min_disk_gib"`
	MinMemoryMiB         types.Int64  `tfsdk:"min_memory_mib"`
	MinVCPUs             types.Int64  `tfsdk:"min_vcpus"`
	ProviderAllow        []string     `tfsdk:"provider_allow"`
	ProviderDeny         []string     `tfsdk:"provider_deny"`
	Region               types.String `tfsdk:"region"`
	Regions              []string     `tfsdk:"regions"`
}

type byokPlacementResult struct {
	CredentialID          string                         `tfsdk:"credential_id"`
	ProviderKey           string                         `tfsdk:"provider_key"`
	PlanProviderID        string                         `tfsdk:"plan_provider_id"`
	ProviderLocationID    string                         `tfsdk:"provider_location_id"`
	CanonicalImageCode    string                         `tfsdk:"canonical_image_code"`
	CanonicalLocationCode string                         `tfsdk:"canonical_location_code"`
	PlanID                int64                          `tfsdk:"plan_id"`
	LocationID            int64                          `tfsdk:"location_id"`
	ImageID               int64                          `tfsdk:"image_id"`
	RegionSlug            *string                        `tfsdk:"region_slug"`
	RegionName            *string                        `tfsdk:"region_name"`
	LocationSlug          *string                        `tfsdk:"location_slug"`
	LocationName          *string                        `tfsdk:"location_name"`
	Specs                 byokPlacementSpecsResult       `tfsdk:"specs"`
	Price                 byokPlacementPriceResult       `tfsdk:"price"`
	Performance           byokPlacementPerformanceResult `tfsdk:"performance"`
}

type byokPlacementSpecsResult struct {
	VCPUs                float64 `tfsdk:"vcpus"`
	MemoryMiB            float64 `tfsdk:"memory_mib"`
	DiskGiB              float64 `tfsdk:"disk_gib"`
	DiskType             string  `tfsdk:"disk_type"`
	CPUTier              string  `tfsdk:"cpu_tier"`
	Architecture         string  `tfsdk:"architecture"`
	IPv4Available        *bool   `tfsdk:"ipv4_available"`
	IPv4Included         *bool   `tfsdk:"ipv4_included"`
	IPv6Included         *bool   `tfsdk:"ipv6_included"`
	IncludedTrafficBytes *int64  `tfsdk:"included_traffic_bytes"`
}

type byokPlacementPriceResult struct {
	HourlyMicros           float64  `tfsdk:"hourly_micros"`
	MonthlyMaximumMicros   *float64 `tfsdk:"monthly_maximum_micros"`
	EstimatedMonthlyMicros float64  `tfsdk:"estimated_monthly_micros"`
	EffectiveHourlyMicros  float64  `tfsdk:"effective_hourly_micros"`
	ComparisonHours        int64    `tfsdk:"comparison_hours"`
	Currency               string   `tfsdk:"currency"`
}

type byokPlacementPerformanceResult struct {
	Score              *float64 `tfsdk:"score"`
	Source             string   `tfsdk:"source"`
	Method             string   `tfsdk:"method"`
	RunID              *string  `tfsdk:"run_id"`
	MeasuredAt         *int64   `tfsdk:"measured_at"`
	ProviderLocationID *string  `tfsdk:"provider_location_id"`
}

func newByokPlacement() datasource.DataSource { return &byokPlacementSource{} }

func (d *byokPlacementSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_byok_placement"
}

func (d *byokPlacementSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configuredClient(req.ProviderData, &resp.Diagnostics)
}

func (d *byokPlacementSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	fields := byokPlacementFields()
	resp.Schema = schema.Schema{
		Description: "Rank placements for one verified BYOC connection or multiple Pro connections.",
		Attributes: map[string]schema.Attribute{
			"id": text("Identifier for this placement query."),
			"credential_id": schema.StringAttribute{Optional: true, Description: "ID of one verified BYOC connection.",
				Validators: []validator.String{stringvalidator.ExactlyOneOf(path.MatchRoot("credential_ids")), stringvalidator.LengthAtLeast(1)}},
			"credential_ids": byokStringList("IDs of 2–10 verified Pro connections.", 2, 10, stringvalidator.LengthAtLeast(1)),
			"sort": schema.StringAttribute{Optional: true, Description: "Ranking order. The API defaults to price.",
				Validators: []validator.String{stringvalidator.OneOf("price", "performance", "balanced")}},
			"requirements": schema.SingleNestedAttribute{Required: true, Description: "Placement requirements.",
				Attributes: byokPlacementFilterFields()},
			"top_match": schema.SingleNestedAttribute{Computed: true, Description: "Highest-ranked candidate, or null when no placement matches.",
				Attributes: fields},
			"candidates": schema.ListNestedAttribute{Computed: true, Description: "Matching placements in ranking order.",
				NestedObject: schema.NestedAttributeObject{Attributes: fields}},
		},
	}
}

func byokPlacementFilterFields() map[string]schema.Attribute {
	limitedString := stringvalidator.LengthBetween(1, 128)
	return map[string]schema.Attribute{
		"image_family": schema.StringAttribute{Required: true, Description: "Image family, for example ubuntu.",
			Validators: []validator.String{limitedString}},
		"architecture": schema.StringAttribute{Optional: true, Description: "CPU architecture.",
			Validators: []validator.String{stringvalidator.OneOf("x86_64", "arm64")}},
		"city":      schema.StringAttribute{Optional: true, Description: "City slug.", Validators: []validator.String{limitedString}},
		"cpu_tiers": byokStringList("Allowed CPU tiers.", 1, 5, stringvalidator.OneOf("shared", "dedicated", "general", "burstable", "unknown")),
		"disk_type": schema.StringAttribute{Optional: true, Description: "Storage type.",
			Validators: []validator.String{stringvalidator.OneOf("nvme", "ssd", "hdd", "unknown")}},
		"ipv4_required":           schema.BoolAttribute{Optional: true, Description: "Whether a public IPv4 address is required."},
		"max_hourly_price_micros": byokIntFilter("Maximum hourly price in millionths of USD.", 9007199254740991),
		"min_disk_gib":            byokIntFilter("Minimum storage in GiB.", 1073741824),
		"min_memory_mib":          byokIntFilter("Minimum memory in MiB.", 1073741824),
		"min_vcpus":               byokIntFilter("Minimum vCPUs.", 4096),
		"provider_allow":          byokStringList("Allowed provider keys.", 1, 64, limitedString),
		"provider_deny":           byokStringList("Excluded provider keys.", 1, 64, limitedString),
		"region":                  schema.StringAttribute{Optional: true, Description: "Region slug.", Validators: []validator.String{limitedString}},
		"regions":                 byokStringList("Alternative region, country, or location selectors.", 1, 64, limitedString),
	}
}

func byokStringList(description string, min, max int, element validator.String) schema.ListAttribute {
	return schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: description,
		Validators: []validator.List{listvalidator.SizeBetween(min, max), listvalidator.ValueStringsAre(element)}}
}

func byokIntFilter(description string, max int64) schema.Int64Attribute {
	return schema.Int64Attribute{Optional: true, Description: description, Validators: []validator.Int64{int64validator.Between(1, max)}}
}

func byokPlacementFields() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"credential_id":           text("Matching BYOC credential ID."),
		"provider_key":            text("Upstream cloud provider key."),
		"plan_provider_id":        text("Provider plan identifier."),
		"provider_location_id":    text("Provider-native location identifier."),
		"canonical_image_code":    text("Canonical image code."),
		"canonical_location_code": text("Canonical location code."),
		"plan_id":                 integer("Catalog plan ID."),
		"location_id":             integer("Catalog location ID."),
		"image_id":                integer("Catalog image ID."),
		"region_slug":             text("Region slug, when available."),
		"region_name":             text("Region name, when available."),
		"location_slug":           text("Location slug, when available."),
		"location_name":           text("Location name, when available."),
		"specs": schema.SingleNestedAttribute{Computed: true, Description: "Compute, storage, and networking specifications.",
			Attributes: map[string]schema.Attribute{
				"vcpus":                  number("vCPU count."),
				"memory_mib":             number("Memory in MiB."),
				"disk_gib":               number("Disk capacity in GiB."),
				"disk_type":              text("Disk type."),
				"cpu_tier":               text("CPU tier."),
				"architecture":           text("CPU architecture."),
				"ipv4_available":         schema.BoolAttribute{Computed: true, Description: "Whether IPv4 is available, or null when unknown."},
				"ipv4_included":          schema.BoolAttribute{Computed: true, Description: "Whether IPv4 is included, or null when unknown."},
				"ipv6_included":          schema.BoolAttribute{Computed: true, Description: "Whether IPv6 is included, or null when unknown."},
				"included_traffic_bytes": integer("Included traffic in bytes, when available."),
			}},
		"price": schema.SingleNestedAttribute{Computed: true, Description: "Comparison prices in millionths of the indicated currency.",
			Attributes: map[string]schema.Attribute{
				"hourly_micros":            number("Hourly price."),
				"monthly_maximum_micros":   number("Monthly maximum, when available."),
				"estimated_monthly_micros": number("Estimated monthly price."),
				"effective_hourly_micros":  number("Effective hourly price."),
				"comparison_hours":         integer("Hours used for the monthly comparison."),
				"currency":                 text("Currency code."),
			}},
		"performance": schema.SingleNestedAttribute{Computed: true, Description: "Benchmark used for performance ranking, when available.",
			Attributes: map[string]schema.Attribute{
				"score":                number("Benchmark score."),
				"source":               text("Benchmark source."),
				"method":               text("Benchmark method."),
				"run_id":               text("Benchmark run ID."),
				"measured_at":          integer("Unix timestamp of the measurement, as returned by the API."),
				"provider_location_id": text("Location where the benchmark ran."),
			}},
	}
}

func (d *byokPlacementSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config byokPlacementQuery
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	f := config.Requirements
	query := client.ByokPlacementSearch{
		CredentialID: config.CredentialID.ValueString(), CredentialIDs: config.CredentialIDs, Sort: config.Sort.ValueString(),
		Requirements: client.ByokPlacementRequirements{
			ImageFamily: f.ImageFamily.ValueString(), Architecture: f.Architecture.ValueString(),
			City: f.City.ValueString(), CPUTiers: f.CPUTiers, DiskType: f.DiskType.ValueString(),
			IPv4Required: f.IPv4Required, MaxHourlyPriceMicros: f.MaxHourlyPriceMicros.ValueInt64(),
			MinDiskGiB: f.MinDiskGiB.ValueInt64(), MinMemoryMiB: f.MinMemoryMiB.ValueInt64(), MinVCPUs: f.MinVCPUs.ValueInt64(),
			ProviderAllow: f.ProviderAllow, ProviderDeny: f.ProviderDeny, Region: f.Region.ValueString(), Regions: f.Regions,
		},
	}
	result, err := d.client.SearchByokPlacements(ctx, query)
	if err != nil {
		resp.Diagnostics.AddError("Could not search BYOC placements", err.Error())
		return
	}
	rows := make([]byokPlacementResult, 0, len(result.Candidates))
	for _, candidate := range result.Candidates {
		rows = append(rows, placementResult(candidate, query.CredentialID))
	}
	var topMatch *byokPlacementResult
	if len(rows) > 0 {
		topMatch = &rows[0]
	}
	identity, err := json.Marshal(query)
	if err != nil {
		resp.Diagnostics.AddError("Could not encode BYOC placement query", err.Error())
		return
	}
	resp.State.Raw = req.Config.Raw
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), d.client.WriteKey("byok-placement", string(identity)))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("top_match"), topMatch)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("candidates"), rows)...)
}

func placementResult(v client.ByokPlacementCandidate, credentialID string) byokPlacementResult {
	if v.CredentialID != "" {
		credentialID = v.CredentialID
	}
	result := byokPlacementResult{
		CredentialID: credentialID, ProviderKey: v.ProviderKey, PlanProviderID: v.PlanProviderID,
		ProviderLocationID: v.ProviderLocationID, CanonicalImageCode: v.CanonicalImageCode,
		CanonicalLocationCode: v.CanonicalLocationCode, PlanID: v.PlanID, LocationID: v.LocationID, ImageID: v.ImageID,
		LocationSlug: v.Location.Slug, LocationName: v.Location.Name,
		Specs: byokPlacementSpecsResult{
			VCPUs: v.Specs.VCPUs, MemoryMiB: v.Specs.MemoryMiB, DiskGiB: v.Specs.DiskGiB, DiskType: v.Specs.DiskType,
			CPUTier: v.Specs.CPUTier, Architecture: v.Specs.Architecture, IPv4Available: placementBool(v.Specs.IPv4Available),
			IPv4Included: placementBool(v.Specs.IPv4Included), IPv6Included: placementBool(v.Specs.IPv6Included),
			IncludedTrafficBytes: v.Specs.IncludedTrafficBytes,
		},
		Price:       byokPlacementPriceResult(v.Price),
		Performance: byokPlacementPerformanceResult(v.Performance),
	}
	if v.Region != nil {
		result.RegionSlug, result.RegionName = v.Region.Slug, v.Region.Name
	}
	return result
}

func placementBool(raw json.RawMessage) *bool {
	var value *bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	return value
}
