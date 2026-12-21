package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

type Plan struct {
	ID           string         `json:"planId"`
	Provider     string         `json:"providerKey"`
	Name         string         `json:"name"`
	CPU          float64        `json:"cpuCores"`
	MemoryMB     float64        `json:"memoryMb"`
	StorageGB    float64        `json:"storageGb"`
	BandwidthGB  *float64       `json:"bandwidthGb"`
	HourlyPrice  *int64         `json:"usdHourlyPriceMicros"`
	Currency     string         `json:"currency"`
	Architecture *string        `json:"architecture"`
	Locations    []PlanLocation `json:"locations"`
}

type PlanLocation struct {
	Code          *string  `json:"canonicalCode"`
	NativeID      string   `json:"locationId"`
	Available     bool     `json:"available"`
	ImageCodes    []string `json:"canonicalImageCodes"`
	HourlyPrice   *int64   `json:"usdHourlyPriceMicros"`
	TrafficBytes  *int64   `json:"includedTrafficBytes"`
	MinimumHours  *int64   `json:"minimumBilledHours"`
	MinimumCharge *int64   `json:"minimumChargeMicros"`
}

type Location struct {
	Code          string   `json:"canonicalCode"`
	Name          string   `json:"name"`
	Zone          *string  `json:"zone"`
	CountryCode   string   `json:"countryCode"`
	City          string   `json:"city"`
	Latitude      *float64 `json:"latitude"`
	Longitude     *float64 `json:"longitude"`
	ProviderCount int64    `json:"providerCount"`
}

type Image struct {
	Code          string  `json:"canonicalCode"`
	Type          string  `json:"type"`
	Name          string  `json:"name"`
	Distribution  *string `json:"distribution"`
	Version       *string `json:"version"`
	Architecture  string  `json:"architecture"`
	AppName       *string `json:"appName"`
	ProviderCount int64   `json:"providerCount"`
}

func (c *Client) Plans(ctx context.Context, filters url.Values) ([]Plan, error) {
	return catalog[Plan](ctx, c, "plans", filters)
}

func (c *Client) Locations(ctx context.Context, filters url.Values) ([]Location, error) {
	return catalog[Location](ctx, c, "locations", filters)
}

func (c *Client) Images(ctx context.Context, filters url.Values) ([]Image, error) {
	return catalog[Image](ctx, c, "images", filters)
}

func catalog[T any](ctx context.Context, c *Client, name string, filters url.Values) ([]T, error) {
	q := make(url.Values, len(filters)+2)
	for key, values := range filters {
		q[key] = values
	}
	q.Set("limit", "200")
	rows := make([]T, 0)
	seen := map[int64]bool{}
	for {
		data, meta, err := fetch[[]T](ctx, c, true, http.MethodGet, "/v1/catalog/"+name, q, nil, "")
		if err != nil {
			return nil, err
		}
		rows = append(rows, data...)
		var page struct {
			Next *int64 `json:"nextCursor"`
		}
		if err := json.Unmarshal(meta, &page); err != nil {
			return nil, errors.New("invalid or missing catalog pagination metadata")
		}
		if page.Next == nil {
			return rows, nil
		}
		if *page.Next < 0 || seen[*page.Next] {
			return nil, errors.New("invalid or repeated catalog pagination cursor")
		}
		seen[*page.Next] = true
		q.Set("cursor", strconv.FormatInt(*page.Next, 10))
	}
}
