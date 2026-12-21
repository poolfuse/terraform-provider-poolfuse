package provider

import (
	"context"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/client"
)

type filter struct {
	key, description string
	validate         []validator.String
	number           bool
}

type catalogSource[T, V any] struct {
	client      *client.Client
	name        string
	description string
	filters     map[string]filter
	fields      map[string]schema.Attribute
	read        func(*client.Client, context.Context, url.Values) ([]T, error)
	convert     func(T) V
}

func (d *catalogSource[T, V]) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.name
}

func (d *catalogSource[T, V]) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configuredClient(req.ProviderData, &resp.Diagnostics)
}

func (d *catalogSource[T, V]) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"id": text("Identifier for this catalog query."),
		d.name: schema.ListNestedAttribute{
			Computed: true, Description: "Matching catalog entries, in API order.",
			NestedObject: schema.NestedAttributeObject{Attributes: d.fields},
		},
	}
	for name, filter := range d.filters {
		if filter.number {
			attrs[name] = schema.Int64Attribute{
				Optional: true, Description: filter.description,
				Validators: []validator.Int64{int64validator.AtLeast(1)},
			}
			continue
		}
		attrs[name] = schema.StringAttribute{Optional: true, Description: filter.description, Validators: filter.validate}
	}
	resp.Schema = schema.Schema{Description: d.description, Attributes: attrs}
}

func (d *catalogSource[T, V]) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	q := make(url.Values)
	for name, filter := range d.filters {
		if filter.number {
			var value types.Int64
			resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(name), &value)...)
			if !value.IsNull() {
				q.Set(filter.key, decimal(value))
			}
		} else {
			var value types.String
			resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(name), &value)...)
			if !value.IsNull() {
				q.Set(filter.key, value.ValueString())
			}
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	rows, err := d.read(d.client, ctx, q)
	if err != nil {
		resp.Diagnostics.AddError("Could not read PoolFuse "+d.name, err.Error())
		return
	}
	values := make([]V, 0, len(rows))
	for _, row := range rows {
		values = append(values, d.convert(row))
	}
	resp.State.Raw = req.Config.Raw
	id := d.name
	if len(q) != 0 {
		id += "?" + q.Encode()
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(d.name), values)...)
}

type planResult struct {
	ID           string               `tfsdk:"plan"`
	Provider     string               `tfsdk:"provider_key"`
	Name         string               `tfsdk:"name"`
	CPU          float64              `tfsdk:"cpu_cores"`
	MemoryMB     float64              `tfsdk:"memory_mb"`
	StorageGB    float64              `tfsdk:"storage_gb"`
	BandwidthGB  *float64             `tfsdk:"bandwidth_gb"`
	HourlyPrice  *int64               `tfsdk:"hourly_price_micros"`
	Currency     string               `tfsdk:"currency"`
	Architecture *string              `tfsdk:"architecture"`
	Locations    []planLocationResult `tfsdk:"locations"`
}

type planLocationResult struct {
	Code          *string  `tfsdk:"canonical_code"`
	NativeID      string   `tfsdk:"location_id"`
	Available     bool     `tfsdk:"available"`
	ImageCodes    []string `tfsdk:"image_codes"`
	HourlyPrice   *int64   `tfsdk:"hourly_price_micros"`
	TrafficBytes  *int64   `tfsdk:"included_traffic_bytes"`
	MinimumHours  *int64   `tfsdk:"minimum_billed_hours"`
	MinimumCharge *int64   `tfsdk:"minimum_charge_micros"`
}

func newPlans() datasource.DataSource {
	return &catalogSource[client.Plan, planResult]{
		name: "plans", description: "List PoolFuse server plans and their available placements.",
		filters: map[string]filter{
			"provider_key":  {key: "provider", description: "Filter by upstream provider key."},
			"location":      {key: "canonicalCode", description: "Filter by canonical location code."},
			"region":        {key: "region", description: "Filter by the upstream region."},
			"zone":          {key: "zone", description: "Filter by network zone."},
			"country_code":  {key: "countryCode", description: "Filter by country code."},
			"city":          {key: "city", description: "Filter by city."},
			"min_cpu":       {key: "min_cpu", description: "Minimum number of CPU cores.", number: true},
			"min_memory_mb": {key: "min_memory_mb", description: "Minimum RAM in MB.", number: true},
		},
		fields: map[string]schema.Attribute{
			"plan":                text("Upstream plan ID to use on a server."),
			"provider_key":        text("Upstream provider key to use on a server."),
			"name":                text("Display name."),
			"cpu_cores":           number("CPU cores."),
			"memory_mb":           number("RAM in MB."),
			"storage_gb":          number("Storage in GB."),
			"bandwidth_gb":        number("Catalog bandwidth in GB when supplied."),
			"hourly_price_micros": integer("Indicative hourly price in millionths of currency."),
			"currency":            text("ISO currency code."),
			"architecture":        text("CPU architecture when supplied."),
			"locations": schema.ListNestedAttribute{
				Computed: true, Description: "Placement availability and indicative pricing by location.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"canonical_code":         text("Canonical location code when supplied."),
					"location_id":            text("Upstream location ID."),
					"available":              schema.BoolAttribute{Computed: true, Description: "Whether the plan is available here."},
					"image_codes":            schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Compatible canonical image codes."},
					"hourly_price_micros":    integer("Indicative hourly price in millionths of currency."),
					"included_traffic_bytes": integer("Included traffic in bytes when supplied."),
					"minimum_billed_hours":   integer("Minimum billable hours when supplied."),
					"minimum_charge_micros":  integer("Minimum price in millionths of currency when supplied."),
				}},
			},
		},
		read: (*client.Client).Plans,
		convert: func(row client.Plan) planResult {
			locations := make([]planLocationResult, 0, len(row.Locations))
			for _, location := range row.Locations {
				imageCodes := location.ImageCodes
				if imageCodes == nil {
					imageCodes = []string{}
				}
				locations = append(locations, planLocationResult{
					Code: location.Code, NativeID: location.NativeID, Available: location.Available,
					ImageCodes: imageCodes, HourlyPrice: location.HourlyPrice, TrafficBytes: location.TrafficBytes,
					MinimumHours: location.MinimumHours, MinimumCharge: location.MinimumCharge,
				})
			}
			return planResult{
				ID: row.ID, Provider: row.Provider, Name: row.Name, CPU: row.CPU, MemoryMB: row.MemoryMB,
				StorageGB: row.StorageGB, BandwidthGB: row.BandwidthGB, HourlyPrice: row.HourlyPrice,
				Currency: row.Currency, Architecture: row.Architecture, Locations: locations,
			}
		},
	}
}

type locationResult struct {
	Code          string   `tfsdk:"canonical_code"`
	Name          string   `tfsdk:"name"`
	Zone          *string  `tfsdk:"zone"`
	CountryCode   string   `tfsdk:"country_code"`
	City          string   `tfsdk:"city"`
	Latitude      *float64 `tfsdk:"latitude"`
	Longitude     *float64 `tfsdk:"longitude"`
	ProviderCount int64    `tfsdk:"provider_count"`
}

func newLocations() datasource.DataSource {
	return &catalogSource[client.Location, locationResult]{
		name: "locations", description: "List canonical PoolFuse locations.",
		filters: map[string]filter{
			"zone":         {key: "zone", description: "Filter by network zone."},
			"country_code": {key: "countryCode", description: "Filter by country code."},
			"search":       {key: "search", description: "Search the location catalog."},
		},
		fields: map[string]schema.Attribute{
			"canonical_code": text("Canonical location code to use on a server."),
			"name":           text("Display name."),
			"zone":           text("Network zone when supplied."),
			"country_code":   text("Country code."),
			"city":           text("City."),
			"latitude":       number("Latitude when supplied."),
			"longitude":      number("Longitude when supplied."),
			"provider_count": integer("Number of upstream providers in the location."),
		},
		read: (*client.Client).Locations,
		convert: func(row client.Location) locationResult {
			return locationResult(row)
		},
	}
}

type imageResult struct {
	Code          string  `tfsdk:"canonical_code"`
	Type          string  `tfsdk:"type"`
	Name          string  `tfsdk:"name"`
	Distribution  *string `tfsdk:"distribution"`
	Version       *string `tfsdk:"version"`
	Architecture  string  `tfsdk:"architecture"`
	AppName       *string `tfsdk:"app_name"`
	ProviderCount int64   `tfsdk:"provider_count"`
}

func newImages() datasource.DataSource {
	return &catalogSource[client.Image, imageResult]{
		name: "images", description: "List canonical PoolFuse server images.",
		filters: map[string]filter{
			"provider_key": {key: "provider", description: "Filter by upstream provider key."},
			"edition":      {key: "edition", description: "Filter by image edition."},
			"type":         {key: "type", description: "Filter by image type, os or app.", validate: []validator.String{stringvalidator.OneOf("os", "app")}},
			"distribution": {key: "distribution", description: "Filter by operating system distribution."},
			"architecture": {key: "architecture", description: "Filter by CPU architecture."},
			"search":       {key: "search", description: "Search the image catalog."},
		},
		fields: map[string]schema.Attribute{
			"canonical_code": text("Canonical image code to use on a server."),
			"type":           text("Image type."),
			"name":           text("Display name."),
			"distribution":   text("Operating system distribution when supplied."),
			"version":        text("Image version when supplied."),
			"architecture":   text("CPU architecture."),
			"app_name":       text("Application name when supplied."),
			"provider_count": integer("Number of upstream providers offering the image."),
		},
		read: (*client.Client).Images,
		convert: func(row client.Image) imageResult {
			return imageResult(row)
		},
	}
}

func text(description string) schema.StringAttribute {
	return schema.StringAttribute{Computed: true, Description: description}
}

func integer(description string) schema.Int64Attribute {
	return schema.Int64Attribute{Computed: true, Description: description}
}

func number(description string) schema.Float64Attribute {
	return schema.Float64Attribute{Computed: true, Description: description}
}
