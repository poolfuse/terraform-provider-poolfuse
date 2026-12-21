package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Placement struct {
	Provider string `json:"providerKey"`
	Plan     string `json:"planProviderId"`
	Location string `json:"canonicalLocationCode"`
	Image    string `json:"canonicalImageCode"`
}

type ServerSpec struct {
	Placement
	Hostname  string   `json:"hostname"`
	SSHKeyIDs []string `json:"sshKeyIds,omitempty"`
}

type Terms struct {
	Version string `json:"version"`
	Digest  string `json:"digest"`
	URL     string `json:"url,omitempty"`
}

type Quote struct {
	Placement
	Action           string          `json:"action"`
	Terms            Terms           `json:"terms"`
	Commercial       json.RawMessage `json:"commercialAcceptance"`
	Traffic          json.RawMessage `json:"traffic"`
	TrafficPolicy    string          `json:"trafficOveragePolicy"`
	TrafficHold      *int64          `json:"trafficHoldMicros"`
	HourlyPrice      int64           `json:"unitPriceMicros"`
	BillingUnit      string          `json:"billingUnit"`
	BillingModePrice json.RawMessage `json:"billingModePrice"`
	MonthlyCompute   *int64          `json:"monthlyCapMicros"`
	MonthlyCapRule   string          `json:"monthlyCapRule"`
	Currency         string          `json:"currency"`
	MinimumHours     *int64          `json:"minimumBilledHours"`
	MinimumCharge    *int64          `json:"minimumChargeMicros"`
	ProviderAUP      struct {
		URL string `json:"url"`
	} `json:"providerAup"`
	Fingerprint string `json:"-"`
}

// quoteFingerprint is the deterministic commercial identity of a quote: the
// credential, the placement, the price and caps, the traffic policy, the
// accepted terms and the provider AUP. It deliberately allowlists fields.
//
// The same API object also carries org-wide wallet projections
// (requiredBalanceMicros, trafficHoldMicros) and volatile identifiers and
// timestamps (quotedAt, effectiveFrom, effectiveTo, resourceId). Wallet state
// moves whenever any other resource in the account is created, so including it
// makes a second `terraform apply` fail with "Commercial quote changed" after
// the first server is provisioned (WS-10a / P-CRIT-30a).
type quoteFingerprint struct {
	Origin           string          `json:"origin"`
	KeyID            string          `json:"keyId"`
	Placement        Placement       `json:"placement"`
	Action           string          `json:"action"`
	HourlyPrice      int64           `json:"unitPriceMicros"`
	Currency         string          `json:"currency"`
	BillingUnit      string          `json:"billingUnit,omitempty"`
	BillingModePrice json.RawMessage `json:"billingModePrice,omitempty"`
	MinimumHours     *int64          `json:"minimumBilledHours,omitempty"`
	MinimumCharge    *int64          `json:"minimumChargeMicros,omitempty"`
	MonthlyCompute   *int64          `json:"monthlyCapMicros,omitempty"`
	MonthlyCapRule   string          `json:"monthlyCapRule,omitempty"`
	Traffic          json.RawMessage `json:"traffic"`
	TrafficPolicy    string          `json:"trafficOveragePolicy"`
	Terms            Terms           `json:"terms"`
	ProviderAUP      string          `json:"providerAupUrl"`
	Commercial       json.RawMessage `json:"commercialAcceptance"`
}

type quoteAcceptance struct {
	Accepted        bool   `json:"accepted"`
	TermsVersion    string `json:"termsVersionId"`
	TermsDigest     string `json:"termsDigest"`
	ProviderAUP     string `json:"providerAupDigest"`
	BillabilityID   string `json:"billabilityPolicyId"`
	BillabilityHash string `json:"billabilityPolicyDigest"`
	TrafficPolicy   string `json:"trafficOveragePolicy"`
}

func (c *Client) Quote(ctx context.Context, p Placement) (Quote, error) {
	p, err := c.resolveImage(ctx, p)
	if err != nil {
		return Quote{}, err
	}
	body := struct {
		Action string `json:"action"`
		Placement
	}{"create", p}
	raw, err := replay(ctx, uuid.NewString(), func(key string) (json.RawMessage, error) {
		data, _, err := fetch[json.RawMessage](ctx, c, true, http.MethodPost, "/v1/resources/commercial-quote", nil, body, key)
		return data, err
	})
	if err != nil {
		return Quote{}, err
	}
	var q Quote
	var acceptance quoteAcceptance
	if err := json.Unmarshal(raw, &q); err != nil {
		return Quote{}, errors.New("invalid commercial quote data")
	}
	if err := json.Unmarshal(q.Commercial, &acceptance); err != nil ||
		!acceptance.Accepted || acceptance.TermsVersion != q.Terms.Version ||
		acceptance.TermsDigest != q.Terms.Digest || acceptance.ProviderAUP == "" ||
		acceptance.BillabilityID == "" || acceptance.BillabilityHash == "" ||
		acceptance.TrafficPolicy != "pay" || q.TrafficPolicy != "pay" {
		return Quote{}, errors.New("commercial quote is missing consistent acceptance terms")
	}
	if q.Action != "create" || q.HourlyPrice <= 0 || q.HourlyPrice > 1<<53-1 || q.Currency == "" ||
		q.Terms.Version == "" || q.Terms.Digest == "" || q.Terms.URL == "" || q.ProviderAUP.URL == "" ||
		q.Provider != p.Provider || q.Plan != p.Plan || q.Location == "" || q.Image != p.Image ||
		len(q.Traffic) == 0 || string(q.Traffic) == "null" {
		return Quote{}, errors.New("commercial quote is missing price, placement, or policy details")
	}
	fingerprint, err := json.Marshal(quoteFingerprint{
		Origin: c.origin, KeyID: c.keyID, Placement: p, Action: q.Action,
		HourlyPrice: q.HourlyPrice, Currency: q.Currency,
		BillingUnit:      q.BillingUnit,
		BillingModePrice: optionalCanonical(q.BillingModePrice),
		MinimumHours:     q.MinimumHours, MinimumCharge: q.MinimumCharge,
		MonthlyCompute: q.MonthlyCompute, MonthlyCapRule: q.MonthlyCapRule,
		Traffic:       json.RawMessage(canonicalJSON(q.Traffic)),
		TrafficPolicy: q.TrafficPolicy,
		Terms:         q.Terms,
		ProviderAUP:   q.ProviderAUP.URL,
		Commercial:    json.RawMessage(canonicalJSON(q.Commercial)),
	})
	if err != nil {
		return Quote{}, fmt.Errorf("encode quote fingerprint: %w", err)
	}
	q.Fingerprint = shaHex(canonicalJSON(fingerprint))
	q.Traffic = json.RawMessage(canonicalJSON(q.Traffic))
	return q, nil
}

// optionalCanonical canonicalizes an optional raw JSON field and drops null so
// absent and explicit-null values fingerprint identically.
func optionalCanonical(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	canonical := canonicalJSON(raw)
	if canonical == "null" {
		return nil
	}
	return json.RawMessage(canonical)
}

func (c *Client) resolveImage(ctx context.Context, p Placement) (Placement, error) {
	images, err := c.Images(ctx, nil)
	if err != nil {
		return Placement{}, err
	}
	var candidates []string
	for _, image := range images {
		if image.Code == p.Image {
			return p, nil
		}
		if image.Distribution != nil && image.Version != nil &&
			strings.EqualFold(*image.Distribution+"-"+*image.Version, p.Image) {
			candidates = append(candidates, image.Code)
		}
	}
	if len(candidates) != 1 {
		if len(candidates) == 0 {
			return Placement{}, fmt.Errorf("image %q was not found in the catalog", p.Image)
		}
		return Placement{}, fmt.Errorf("image %q is ambiguous, use one of the canonical codes: %s", p.Image, strings.Join(candidates, ", "))
	}
	p.Image = candidates[0]
	return p, nil
}

type IP struct {
	Address   string `json:"address"`
	Version   int    `json:"version"`
	IsPrimary bool   `json:"isPrimary"`
}

type Status struct {
	Phase      string `json:"phase"`
	Hostname   string `json:"hostname"`
	PowerState string `json:"powerState"`
	IPs        []IP   `json:"ips"`
}

type Resource struct {
	ID                  string            `json:"id"`
	Kind                string            `json:"kind"`
	Spec                ServerSpec        `json:"spec"`
	Status              Status            `json:"status"`
	Labels              map[string]string `json:"labels"`
	Version             int64             `json:"version"`
	Phase               string            `json:"phase"`
	ProviderConfirmedAt *int64            `json:"providerConfirmedAt"`
	DeletionAcceptedAt  *int64            `json:"deletionAcceptedAt"`
}

func (r Resource) LifecyclePhase() string {
	if r.Phase != "" {
		return r.Phase
	}
	return r.Status.Phase
}

func (r Resource) Address(v int) string {
	return primaryAddress(r.Status.IPs, v)
}

func primaryAddress(ips []IP, v int) string {
	var first string
	for _, address := range ips {
		ip := net.ParseIP(address.Address)
		if ip == nil || (ip.To4() != nil) != (v == 4) {
			continue
		}
		if address.IsPrimary {
			return address.Address
		}
		if first == "" {
			first = address.Address
		}
	}
	return first
}

type Acceptance struct {
	Status          string `json:"status"`
	ResourceID      string `json:"resourceId"`
	Action          string `json:"action"`
	TaskID          string `json:"taskId"`
	ExpectedVersion *int64 `json:"expectedVersion"`
}

func (c *Client) GetServer(ctx context.Context, id string, includeDeleted bool) (Resource, error) {
	if id == "" || id == "." || id == ".." {
		return Resource{}, errors.New("invalid server ID")
	}
	var q url.Values
	if includeDeleted {
		q = url.Values{"includeDeleted": {"true"}}
	}
	r, _, err := fetch[Resource](ctx, c, true, http.MethodGet, serverPath(id), q, nil, "")
	if err == nil && (r.ID != id || (r.Kind != "compute.instance" && r.Phase == "")) {
		return Resource{}, errors.New("API returned an unexpected resource ID or kind")
	}
	return r, err
}

func serverPath(id string) string {
	return "/v1/resources/" + url.PathEscape(id)
}

func (c *Client) CreateServer(ctx context.Context, spec ServerSpec, quote Quote, key string) (Acceptance, error) {
	spec.Placement = quote.Placement
	body := struct {
		Kind       string          `json:"kind"`
		Spec       ServerSpec      `json:"spec"`
		Terms      Terms           `json:"terms"`
		Commercial json.RawMessage `json:"commercialAcceptance"`
	}{
		Kind: "compute.instance", Spec: spec,
		Terms:      Terms{Version: quote.Terms.Version, Digest: quote.Terms.Digest},
		Commercial: quote.Commercial,
	}
	return replay(ctx, key, func(key string) (Acceptance, error) {
		return c.sendAcceptance(ctx, http.MethodPost, "/v1/resources", nil, body, key, "", "provision")
	})
}

// acceptanceEnvelope is the body of every accepted-action response. POST
// /v1/resources can answer 202 with either AcceptedAction or KeyApprovalPending
// (api/openapi.yaml: POST /v1/resources 202 oneOf), and the approval body has no
// data, so the receipt and the error envelope must be decoded together.
type acceptanceEnvelope struct {
	Acceptance
	Errors []struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	} `json:"errors"`
	Meta struct {
		ApprovalID    string `json:"approvalId"`
		ApprovalURL   string `json:"approvalUrl"`
		CorrelationID string `json:"correlationId"`
	} `json:"meta"`
}

func (c *Client) sendAcceptance(ctx context.Context, method, path string, q url.Values, body any, key, id, action string) (Acceptance, error) {
	var envelope acceptanceEnvelope
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return Acceptance{}, err
		}
	}
	if _, err := c.request(ctx, true, method, path, q, raw, key, &envelope); err != nil {
		return Acceptance{}, err
	}
	// A 2xx approval envelope means no resource exists and no write is pending:
	// the operator must approve the request in the dashboard. It is not an
	// ambiguous outcome, so it must not be retried into "outcome unknown".
	for _, issue := range envelope.Errors {
		if issue.Code == "key_policy_approval_pending" {
			detail := "account owner approval required"
			if envelope.Meta.ApprovalURL != "" {
				detail += ": approve at " + envelope.Meta.ApprovalURL
			}
			if envelope.Meta.ApprovalID != "" {
				detail += " (approval ID " + envelope.Meta.ApprovalID + ")"
			}
			return Acceptance{}, &APIError{
				Status: http.StatusAccepted, Code: issue.Code, Detail: detail,
				CorrelationID: envelope.Meta.CorrelationID,
			}
		}
	}
	receipt := envelope.Acceptance
	if receipt.Status != "accepted" || receipt.ResourceID == "" || receipt.Action != action ||
		(id != "" && receipt.ResourceID != id) || receipt.TaskID == "" {
		return Acceptance{}, &APIError{Code: "invalid_receipt", Detail: "missing or unexpected operation receipt", Ambiguous: true}
	}
	return receipt, nil
}

// replay uses the same key and payload to recover the original receipt. Once a
// write could have committed, a later error cannot establish that it failed.
func replay[T any](ctx context.Context, key string, attempt func(string) (T, error)) (T, error) {
	var zero T
	ambiguous := false
	for i := 0; ; i++ {
		result, err := attempt(key)
		if err == nil {
			return result, nil
		}
		unknown := outcomeUnknown(err)
		if !ambiguous && !unknown {
			return zero, err
		}
		if !unknown || i == 2 || ctx.Err() != nil {
			return zero, &unknownOutcome{key: key, cause: err}
		}
		ambiguous = true
		if err := sleep(ctx, time.Duration(i+1)*250*time.Millisecond); err != nil {
			return zero, &unknownOutcome{key: key, cause: err}
		}
	}
}

func failedPhase(phase string) bool {
	return phase == "failed" || phase == "error" || phase == "unknown"
}

func (c *Client) WaitReady(ctx context.Context, id string) (Resource, error) {
	var last Resource
	err := c.poll(ctx, "server "+id+" readiness", func() (bool, error) {
		r, err := c.GetServer(ctx, id, false)
		if err != nil {
			return false, err
		}
		last = r
		phase := r.LifecyclePhase()
		if failedPhase(phase) {
			return false, fmt.Errorf("server %s provisioning reached phase %q", id, phase)
		}
		if phase != "running" && phase != "ready" && phase != "active" {
			return false, nil
		}
		for _, address := range r.Status.IPs {
			if address.IsPrimary && net.ParseIP(address.Address).To4() != nil {
				return true, nil
			}
		}
		return false, nil
	})
	return last, err
}

func (c *Client) SetLabels(ctx context.Context, id string, version int64, labels map[string]string) (Resource, error) {
	body := struct {
		Labels  map[string]string `json:"labels"`
		Version int64             `json:"version"`
	}{labels, version}
	raw, _ := json.Marshal(body)
	key := c.WriteKey("labels", id, string(raw))
	r, err := replay(ctx, key, func(key string) (Resource, error) {
		r, _, err := fetch[Resource](ctx, c, true, http.MethodPost, serverPath(id)+"/labels", nil, body, key)
		return r, err
	})
	if err == nil && (r.ID != id || r.Kind != "compute.instance") {
		return Resource{}, errors.New("API returned an unexpected resource after setting labels")
	}
	return r, err
}

func (c *Client) DeleteServer(ctx context.Context, id string, settlement *int64) error {
	r, err := c.GetServer(ctx, id, true)
	if IsNotFound(err) {
		// The API has no row for this tenant: nothing exists to bill, so the
		// destroy already holds. Reporting an error here fails `terraform
		// destroy` for a server that is provably gone.
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot verify deletion status for server %s: %w", id, err)
	}
	if r.ProviderConfirmedAt != nil {
		return nil
	}
	if r.DeletionAcceptedAt != nil {
		return c.waitDeleted(ctx, id)
	}

	q := url.Values{}
	if settlement != nil {
		q.Set("confirmTrafficSettlementMicros", strconv.FormatInt(*settlement, 10))
	}
	key := c.WriteKey("terminate", id, q.Encode())
	_, err = c.sendAcceptance(ctx, http.MethodDelete, serverPath(id), q, nil, key, id, "terminate")
	if err != nil && !outcomeUnknown(err) && !IsNotFound(err) {
		return err
	}
	if waitErr := c.waitDeleted(ctx, id); waitErr != nil {
		if err != nil {
			return fmt.Errorf("could not reconcile termination for idempotency key %s: %w (dispatch returned %v)", key, waitErr, err)
		}
		return waitErr
	}
	return nil
}

func (c *Client) waitDeleted(ctx context.Context, id string) error {
	return c.poll(ctx, "provider-confirmed deletion of server "+id, func() (bool, error) {
		r, err := c.GetServer(ctx, id, true)
		if err != nil {
			return false, err
		}
		if failedPhase(r.LifecyclePhase()) && r.DeletionAcceptedAt != nil {
			return false, fmt.Errorf("server %s termination reached phase %q", id, r.LifecyclePhase())
		}
		return r.ProviderConfirmedAt != nil, nil
	})
}

func (c *Client) poll(ctx context.Context, description string, check func() (bool, error)) error {
	delay := c.pollInterval
	var lastTransient error
	for {
		if err := ctx.Err(); err != nil {
			if lastTransient != nil {
				return fmt.Errorf("waiting for %s: %w (last API error: %v)", description, err, lastTransient)
			}
			return fmt.Errorf("waiting for %s: %w", description, err)
		}
		done, err := check()
		if done && err == nil {
			return nil
		}
		wait := delay
		if err != nil && ctx.Err() == nil {
			var api *APIError
			if !errors.As(err, &api) || !(api.Status == 503 || retryRead(api)) {
				return fmt.Errorf("waiting for %s: %w", description, err)
			}
			lastTransient = err
			wait = max(wait, api.RetryAfter)
		}
		_ = sleep(ctx, wait)
		delay = min(2*delay, 5*time.Second)
	}
}
