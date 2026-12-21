package client

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// quotePlacement is the resolved placement every quote test requests.
func quotePlacement() Placement {
	return Placement{Provider: "upstream", Plan: "small", Location: "global:US:city", Image: "ubuntu:24.04"}
}

// quoteResponse is a complete commercial quote as the API returns it. It
// includes the org-wide wallet projection (requiredBalanceMicros) and the
// volatile fields (quotedAt, effectiveFrom, effectiveTo, resourceId) that must
// never enter the fingerprint.
func quoteResponse() map[string]any {
	digest := strings.Repeat("a", 64)
	return map[string]any{
		"action": "create", "resourceId": nil, "providerKey": "upstream", "planProviderId": "small",
		"canonicalImageCode": "ubuntu:24.04", "canonicalLocationCode": "global:US:city",
		"unitPriceMicros": 12000, "unitPriceMinor": 1.2, "currency": "USD",
		"effectiveFrom": 1, "effectiveTo": nil, "quotedAt": 1, "billingUnit": "active_hour",
		"terms":       map[string]any{"version": "2026-01", "digest": digest, "url": "https://example.invalid/terms"},
		"providerAup": map[string]any{"provider": "upstream", "url": "https://example.invalid/aup"},
		"traffic": map[string]any{
			"includedBytes": "1000000000", "proration": "hourly", "policyOptions": []string{"pay"},
			"overage": map[string]any{"customerMicros": "2000", "unitBytes": "1000000"},
		},
		"trafficHoldMicros": 50000, "trafficOveragePolicy": "pay",
		"minimumBilledHours": 2, "minimumChargeMicros": 24000,
		"billabilityPolicy": map[string]any{"id": "policy", "digest": digest, "payload": map[string]any{}},
		"commercialAcceptance": map[string]any{
			"accepted": true, "providerAupDigest": digest, "termsVersionId": "2026-01", "termsDigest": digest,
			"billabilityPolicyId": "policy", "billabilityPolicyDigest": digest, "trafficOveragePolicy": "pay",
			"monthlyCapMicros": 8000000, "monthlyCapRule": "utc_calendar_month_v1",
		},
		"monthlyCapMicros": 8000000, "monthlyCapRule": "utc_calendar_month_v1",
		// Org-wide wallet projections: they move when any other resource in the
		// same account is created and must stay out of the fingerprint.
		"requiredBalanceMicros": 100000, "walletHeadroomMicros": -25000,
	}
}

// quoteAPI serves the image catalog and one mutable commercial quote, so every
// variant is quoted by the same client (the origin and API key are part of the
// fingerprint).
type quoteAPI struct {
	mu    sync.Mutex
	quote map[string]any
}

func newQuoteAPI(t *testing.T) (*quoteAPI, *Client) {
	t.Helper()
	api := &quoteAPI{quote: quoteResponse()}
	return api, testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/catalog/images":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"canonicalCode":"ubuntu:24.04","type":"os","name":"Ubuntu","architecture":"amd64","providerCount":1}],"meta":{"nextCursor":null}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/resources/commercial-quote":
			var req struct {
				Action string
				Placement
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("invalid quote request: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			api.mu.Lock()
			quote := maps.Clone(api.quote)
			api.mu.Unlock()
			// Echo the requested placement the way the API does.
			quote["providerKey"], quote["planProviderId"] = req.Provider, req.Plan
			quote["canonicalImageCode"], quote["canonicalLocationCode"] = req.Image, req.Location
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": quote})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})
}

// set replaces the served quote with a fresh base object after applying one
// mutation.
func (a *quoteAPI) set(mutate func(map[string]any)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	quote := quoteResponse()
	if mutate != nil {
		mutate(quote)
	}
	a.quote = quote
}

func quoteObject(t *testing.T, quote map[string]any, key string) map[string]any {
	t.Helper()
	object, ok := quote[key].(map[string]any)
	if !ok {
		t.Fatalf("%q is not an object: %T", key, quote[key])
	}
	return object
}

// TestQuoteFingerprintIgnoresOrgWideState pins WS-10a / P-CRIT-30a: creating a
// second server in one apply moves the org wallet projection and the quote
// timestamps, and the fingerprint must not move with them. Every field a
// reviewed price actually depends on must still change the fingerprint.
func TestQuoteFingerprintIgnoresOrgWideState(t *testing.T) {
	api, c := newQuoteAPI(t)
	baseline, err := c.Quote(context.Background(), quotePlacement())
	if err != nil {
		t.Fatalf("baseline quote: %v", err)
	}
	if baseline.Fingerprint == "" {
		t.Fatal("quote has no fingerprint")
	}

	for _, tt := range []struct {
		name    string
		mutate  func(map[string]any)
		changes bool
	}{
		{"requiredBalanceMicros", func(q map[string]any) { q["requiredBalanceMicros"] = 999999999 }, false},
		{"negative requiredBalanceMicros", func(q map[string]any) { q["requiredBalanceMicros"] = -42 }, false},
		{"trafficHoldMicros", func(q map[string]any) { q["trafficHoldMicros"] = 123456 }, false},
		{"quotedAt", func(q map[string]any) { q["quotedAt"] = 99 }, false},
		{"effectiveFrom", func(q map[string]any) { q["effectiveFrom"] = 2 }, false},
		{"effectiveTo", func(q map[string]any) { q["effectiveTo"] = 3 }, false},
		{"resourceId", func(q map[string]any) { q["resourceId"] = "server-9" }, false},
		{"extra wallet field", func(q map[string]any) { q["accountPoolHeadroomMicros"] = 7 }, false},
		{"dropped wallet field", func(q map[string]any) { delete(q, "requiredBalanceMicros") }, false},

		{"unitPriceMicros", func(q map[string]any) { q["unitPriceMicros"] = 12001 }, true},
		{"currency", func(q map[string]any) { q["currency"] = "EUR" }, true},
		{"billingUnit", func(q map[string]any) { q["billingUnit"] = "active_second" }, true},
		{"monthlyCapMicros", func(q map[string]any) { q["monthlyCapMicros"] = 8000001 }, true},
		{"monthlyCapRule", func(q map[string]any) { q["monthlyCapRule"] = "rolling_30d_v1" }, true},
		{"minimumBilledHours", func(q map[string]any) { q["minimumBilledHours"] = 3 }, true},
		{"minimumChargeMicros", func(q map[string]any) { q["minimumChargeMicros"] = 24001 }, true},
		{"traffic", func(q map[string]any) {
			quoteObject(t, quoteObject(t, q, "traffic"), "overage")["customerMicros"] = "2001"
		}, true},
		{"terms digest", func(q map[string]any) {
			quoteObject(t, q, "terms")["digest"] = strings.Repeat("b", 64)
			quoteObject(t, q, "commercialAcceptance")["termsDigest"] = strings.Repeat("b", 64)
		}, true},
		{"terms version", func(q map[string]any) {
			quoteObject(t, q, "terms")["version"] = "2026-02"
			quoteObject(t, q, "commercialAcceptance")["termsVersionId"] = "2026-02"
		}, true},
		{"terms url", func(q map[string]any) { quoteObject(t, q, "terms")["url"] = "https://example.invalid/terms-v2" }, true},
		{"providerAup url", func(q map[string]any) { quoteObject(t, q, "providerAup")["url"] = "https://example.invalid/aup-v2" }, true},
		{"commercial acceptance cap", func(q map[string]any) {
			quoteObject(t, q, "commercialAcceptance")["monthlyCapMicros"] = 8000001
		}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api.set(tt.mutate)
			q, err := c.Quote(context.Background(), quotePlacement())
			if err != nil {
				t.Fatalf("quote: %v", err)
			}
			if changed := q.Fingerprint != baseline.Fingerprint; changed != tt.changes {
				t.Fatalf("fingerprint changed = %t, want %t (%s vs %s)", changed, tt.changes, q.Fingerprint, baseline.Fingerprint)
			}
		})
	}

	t.Run("placement", func(t *testing.T) {
		api.set(nil)
		placement := quotePlacement()
		placement.Plan = "medium"
		q, err := c.Quote(context.Background(), placement)
		if err != nil {
			t.Fatalf("quote: %v", err)
		}
		if q.Fingerprint == baseline.Fingerprint {
			t.Fatal("a changed placement kept the fingerprint")
		}
	})

	t.Run("credential", func(t *testing.T) {
		api.set(nil)
		placement := quotePlacement()
		other, err := New(c.origin, "other-key", "test-secret")
		if err != nil {
			t.Fatal(err)
		}
		q, err := other.Quote(context.Background(), placement)
		if err != nil {
			t.Fatalf("quote: %v", err)
		}
		if q.Fingerprint == baseline.Fingerprint {
			t.Fatal("a different API key ID kept the fingerprint")
		}
	})
}
