package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	byokCredentials = "/v1/byok/credentials"
	byokServers     = "/v1/byok/servers"
	byokLeases      = "/v1/byok/leases"
)

type ByokCredential struct {
	ID          string `json:"id"`
	ProviderKey string `json:"providerKey"`
	Label       string `json:"label"`
	Kind        string `json:"kind"`
	Status      string `json:"status"`
	ValidatedAt *int64 `json:"validatedAt"`
	CreatedAt   *int64 `json:"createdAt"`
}

type ByokRelay struct {
	URL   string `json:"url"`
	KeyID string `json:"keyId"`
}

type ByokCredentialSpec struct {
	ProviderKey   string          `json:"providerKey"`
	Label         string          `json:"label"`
	Kind          string          `json:"kind,omitempty"`
	Relay         *ByokRelay      `json:"relay,omitempty"`
	HetznerMarker string          `json:"hetznerMarker,omitempty"`
	Config        json.RawMessage `json:"config,omitempty"`
	Credential    json.RawMessage `json:"credential,omitempty"`
}

type ByokRelayHealth struct {
	IdentityOK   bool   `json:"identityOk"`
	Version      string `json:"version"`
	LeaseCapable bool   `json:"leaseCapable"`
	Reaper       *struct {
		Ready           bool    `json:"ready"`
		AlarmArmed      bool    `json:"alarmArmed"`
		Overdue         int64   `json:"overdue"`
		LastReaperError *string `json:"lastReaperError"`
	} `json:"reaper"`
}

type ByokRelaySigningKey struct {
	ID             string `json:"id"`
	PublicKey      string `json:"publicKey"`
	MinimumVersion string `json:"minimumVersion"`
	ConnectionID   string `json:"connectionId"`
}

func (c *Client) CreateByokCredential(ctx context.Context, spec ByokCredentialSpec, key string) (ByokCredential, error) {
	if spec.Kind == "custodial" || spec.Kind == "" {
		// The custodial branch of the API schema omits kind and requires config.
		spec.Kind = ""
		if len(spec.Config) == 0 {
			spec.Config = json.RawMessage("{}")
		}
	}
	return byokWrite(ctx, c, http.MethodPost, byokCredentials, spec, key, spec.Kind == "", byokData(func(v ByokCredential) bool {
		return v.ID != "" && v.Status != ""
	}))
}

func (c *Client) ValidateByokCredential(ctx context.Context, id, key string) (ByokCredential, error) {
	path, err := byokPath(byokCredentials, id)
	if err != nil {
		return ByokCredential{}, err
	}
	return byokWrite(ctx, c, http.MethodPost, path+"/validate", nil, key, true, byokData(func(v ByokCredential) bool {
		return v.ID == id && v.Status == "validated"
	}))
}

func (c *Client) ListByokCredentials(ctx context.Context) ([]ByokCredential, error) {
	return listByok[ByokCredential](ctx, c, byokCredentials, nil)
}

func (c *Client) GetByokCredentialByID(ctx context.Context, id string) (ByokCredential, error) {
	if _, err := byokPath(byokCredentials, id); err != nil {
		return ByokCredential{}, err
	}
	var result ByokCredential
	err := scanByok(ctx, c, byokCredentials, nil, func(credential ByokCredential) bool {
		if credential.ID != id {
			return false
		}
		result = credential
		return true
	})
	if err == nil && (result.ID == "" || result.Status == "deleted") {
		// Synthesised from a successful list, so it carries the same typed
		// not-found meaning as the API's 404 envelope.
		err = &APIError{Status: http.StatusNotFound, Code: "not_found", Detail: "BYOC credential not found",
			JSON: true, NotFound: true}
	}
	return result, err
}

func (c *Client) DeleteByokCredential(ctx context.Context, id, key string) error {
	path, err := byokPath(byokCredentials, id)
	if err != nil {
		return err
	}
	_, err = byokWrite(ctx, c, http.MethodDelete, path, nil, key, false, byokData(func(v ByokCredential) bool {
		return v.ID == id && v.Status == "deleted"
	}))
	return err
}

func (c *Client) GetByokRelayHealth(ctx context.Context, id string) (ByokRelayHealth, error) {
	path, err := byokPath(byokCredentials, id)
	if err != nil {
		return ByokRelayHealth{}, err
	}
	result, _, err := fetch[ByokRelayHealth](ctx, c, true, http.MethodGet, path+"/relay-health", nil, nil, "")
	return result, err
}

func (c *Client) GetByokRelaySigningKey(ctx context.Context) (ByokRelaySigningKey, error) {
	result, _, err := fetch[ByokRelaySigningKey](ctx, c, true, http.MethodGet, byokCredentials+"/relay-signing-key", nil, nil, "")
	return result, err
}

type ByokPlacementRequirements struct {
	ImageFamily          string   `json:"imageFamily"`
	Architecture         string   `json:"architecture,omitempty"`
	City                 string   `json:"city,omitempty"`
	CPUTiers             []string `json:"cpuTiers,omitempty"`
	DiskType             string   `json:"diskType,omitempty"`
	IPv4Required         *bool    `json:"ipv4Required,omitempty"`
	MaxHourlyPriceMicros int64    `json:"maxHourlyPriceMicros,omitempty"`
	MinDiskGiB           int64    `json:"minDiskGiB,omitempty"`
	MinMemoryMiB         int64    `json:"minMemoryMiB,omitempty"`
	MinVCPUs             int64    `json:"minVcpus,omitempty"`
	ProviderAllow        []string `json:"providerAllow,omitempty"`
	ProviderDeny         []string `json:"providerDeny,omitempty"`
	Region               string   `json:"region,omitempty"`
	Regions              []string `json:"regions,omitempty"`
}

type ByokPlacementSearch struct {
	CredentialID  string                    `json:"credentialId,omitempty"`
	CredentialIDs []string                  `json:"credentialIds,omitempty"`
	Requirements  ByokPlacementRequirements `json:"requirements"`
	Sort          string                    `json:"sort,omitempty"`
}

type ByokPlacementCandidate struct {
	CredentialID          string                   `json:"credentialId"`
	ProviderKey           string                   `json:"providerKey"`
	PlanProviderID        string                   `json:"planProviderId"`
	ProviderLocationID    string                   `json:"providerLocationId"`
	CanonicalImageCode    string                   `json:"canonicalImageCode"`
	CanonicalLocationCode string                   `json:"canonicalLocationCode"`
	PlanID                int64                    `json:"planId"`
	LocationID            int64                    `json:"locationId"`
	ImageID               int64                    `json:"imageId"`
	Region                *ByokPlacementPlace      `json:"region"`
	Location              ByokPlacementPlace       `json:"location"`
	Specs                 ByokPlacementSpecs       `json:"specs"`
	Price                 ByokPlacementPrice       `json:"price"`
	Performance           ByokPlacementPerformance `json:"performance"`
}

type ByokPlacementPlace struct {
	Slug *string `json:"slug"`
	Name *string `json:"name"`
}

type ByokPlacementSpecs struct {
	VCPUs                float64         `json:"vcpus"`
	MemoryMiB            float64         `json:"memoryMiB"`
	DiskGiB              float64         `json:"diskGiB"`
	DiskType             string          `json:"diskType"`
	CPUTier              string          `json:"cpuTier"`
	Architecture         string          `json:"architecture"`
	IPv4Available        json.RawMessage `json:"ipv4Available"`
	IPv4Included         json.RawMessage `json:"ipv4Included"`
	IPv6Included         json.RawMessage `json:"ipv6Included"`
	IncludedTrafficBytes *int64          `json:"includedTrafficBytes"`
}

type ByokPlacementPrice struct {
	HourlyMicros           float64  `json:"hourlyMicros"`
	MonthlyMaximumMicros   *float64 `json:"monthlyMaximumMicros"`
	EstimatedMonthlyMicros float64  `json:"estimatedMonthlyMicros"`
	EffectiveHourlyMicros  float64  `json:"effectiveHourlyMicros"`
	ComparisonHours        int64    `json:"comparisonHours"`
	Currency               string   `json:"currency"`
}

type ByokPlacementPerformance struct {
	Score              *float64 `json:"score"`
	Source             string   `json:"source"`
	Method             string   `json:"method"`
	RunID              *string  `json:"runId"`
	MeasuredAt         *int64   `json:"measuredAt"`
	ProviderLocationID *string  `json:"providerLocationId"`
}

type ByokPlacementSearchResult struct {
	Candidates []ByokPlacementCandidate `json:"candidates"`
	Excluded   []struct {
		ProviderKey        string   `json:"providerKey"`
		PlanProviderID     string   `json:"planProviderId"`
		ProviderLocationID *string  `json:"providerLocationId"`
		Reasons            []string `json:"reasons"`
	} `json:"excluded"`
}

func (c *Client) SearchByokPlacements(ctx context.Context, spec ByokPlacementSearch) (ByokPlacementSearchResult, error) {
	return fetchResponse(ctx, c, true, http.MethodPost, "/v1/byok/placements/search", nil, spec, "", func(v ByokPlacementSearchResult) error {
		if v.Candidates == nil {
			return invalidResponse(http.MethodGet, "placement response has no candidates array")
		}
		return nil
	})
}

type ByokAccess struct {
	SSHPublicKeys []string `json:"sshPublicKeys,omitempty"`
	Password      string   `json:"password,omitempty"`
}

type ByokServerSpec struct {
	CredentialID string            `json:"credentialId"`
	Hostname     string            `json:"hostname"`
	Region       string            `json:"region"`
	PlanID       string            `json:"planId"`
	ImageID      string            `json:"imageId"`
	Labels       map[string]string `json:"labels,omitempty"`
	VolumeIDs    []string          `json:"volume_ids,omitempty"`
	ByokAccess
}

type ByokServer struct {
	ID           string            `json:"id"`
	CredentialID string            `json:"credentialId"`
	Hostname     string            `json:"hostname"`
	Region       string            `json:"region"`
	PlanID       string            `json:"planId"`
	ImageID      string            `json:"imageId"`
	Phase        string            `json:"phase"`
	Action       string            `json:"action"`
	OperationID  string            `json:"operationId"`
	CreatedAt    *int64            `json:"createdAt"`
	Labels       map[string]string `json:"labels"`
	Instance     *struct {
		ProviderInstanceID string `json:"providerInstanceId"`
		Hostname           string `json:"hostname"`
		Power              string `json:"power"`
		Addresses          []IP   `json:"addresses"`
	} `json:"instance"`
}

func (r ByokServer) Address(version int) string {
	if r.Instance == nil {
		return ""
	}
	return primaryAddress(r.Instance.Addresses, version)
}

type ByokServerOperation struct {
	ID          string `json:"id"`
	OperationID string `json:"operationId"`
}

func (c *Client) CreateByokServer(ctx context.Context, spec ByokServerSpec, key string) (ByokServerOperation, error) {
	return byokWrite(ctx, c, http.MethodPost, byokServers, spec, key, spec.Password != "", byokData(func(v ByokServerOperation) bool {
		return v.ID != "" && v.OperationID != ""
	}))
}

func (c *Client) GetByokServer(ctx context.Context, id string) (ByokServer, error) {
	path, err := byokPath(byokServers, id)
	if err != nil {
		return ByokServer{}, err
	}
	result, _, err := fetch[ByokServer](ctx, c, true, http.MethodGet, path, nil, nil, "")
	if err == nil && (result.ID != id || result.Phase == "") {
		return ByokServer{}, invalidResponse(http.MethodGet, "unexpected BYOC server ID or missing phase")
	}
	return result, err
}

func (c *Client) ListByokServers(ctx context.Context) ([]ByokServer, error) {
	return listByok[ByokServer](ctx, c, byokServers, nil)
}

// SetByokServerLabels replaces a BYOK server's labels in place. The route is
// POST /v1/byok/servers/:id/labels (src/modules/byok/routes.ts), the body is
// exactly {labels}, and it is refused with 409 while the server is applying a
// transition or terminated, so the caller must be idle.
func (c *Client) SetByokServerLabels(ctx context.Context, id string, labels map[string]string) (ByokServer, error) {
	return c.SetByokServerLabelsWithNonce(ctx, id, labels, "")
}

// SetByokServerLabelsWithNonce replaces a BYOC server's labels in place with an
// optional per-attempt nonce in the idempotency key so retrying after a 409
// transition conflict reaches the route instead of replaying a cached 409.
func (c *Client) SetByokServerLabelsWithNonce(ctx context.Context, id string, labels map[string]string, nonce string) (ByokServer, error) {
	if labels == nil {
		labels = map[string]string{}
	}
	path, err := byokPath(byokServers, id)
	if err != nil {
		return ByokServer{}, err
	}
	body := struct {
		Labels map[string]string `json:"labels"`
	}{Labels: labels}
	raw, err := json.Marshal(body)
	if err != nil {
		return ByokServer{}, err
	}
	parts := []string{"byok-server-labels", id, string(raw)}
	if nonce != "" {
		parts = append(parts, nonce)
	}
	key := c.WriteKey(parts...)
	return replay(ctx, key, func(key string) (ByokServer, error) {
		server, _, err := fetch[ByokServer](ctx, c, true, http.MethodPost, path+"/labels", nil, body, key)
		if err != nil {
			return ByokServer{}, err
		}
		if server.ID != id || server.Phase == "" || !maps.Equal(server.Labels, labels) {
			return ByokServer{}, invalidResponse(http.MethodPost, "unexpected BYOC server after setting labels")
		}
		return server, nil
	})
}

func (c *Client) ByokServerAction(ctx context.Context, id, action, key string) (ByokServerOperation, error) {
	path, err := byokPath(byokServers, id)
	if err != nil {
		return ByokServerOperation{}, err
	}
	switch action {
	case "start", "stop", "reboot", "terminate":
	default:
		return ByokServerOperation{}, errors.New("invalid BYOC server action")
	}
	body := struct {
		Action string `json:"action"`
	}{Action: action}
	return byokWrite(ctx, c, http.MethodPost, path+"/actions", body, key, false, byokData(func(v ByokServerOperation) bool {
		return v.ID == id && v.OperationID != ""
	}))
}

func (c *Client) WaitByokServer(ctx context.Context, id, phase, operationID string) (ByokServer, error) {
	var last ByokServer
	err := c.poll(ctx, "BYOC server "+id+" to reach "+phase, func() (bool, error) {
		r, err := c.GetByokServer(ctx, id)
		if IsNotFound(err) && phase == "terminated" {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		last = r
		if r.Phase == "terminated" && phase == "terminated" {
			return true, nil
		}
		if r.Phase == "terminated" || (failedPhase(r.Phase) && (operationID == "" || r.OperationID == operationID)) {
			return false, fmt.Errorf("BYOC server %s reached phase %q", id, r.Phase)
		}
		return r.Phase == phase && (operationID == "" || r.OperationID == operationID), nil
	})
	return last, err
}

type ByokLeaseSpec struct {
	CredentialID string            `json:"credentialId"`
	PlanID       string            `json:"planId"`
	Region       string            `json:"region"`
	ImageID      string            `json:"imageId"`
	TTLSeconds   int64             `json:"ttlSeconds"`
	MaxUSD       string            `json:"maxUsd,omitempty"`
	Hostname     string            `json:"hostname,omitempty"`
	UserData     string            `json:"userData,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	ByokAccess
}

type ByokLease struct {
	ID                string            `json:"id"`
	Provider          string            `json:"provider"`
	State             string            `json:"state"`
	CredentialID      string            `json:"credentialId"`
	PlanID            string            `json:"planId"`
	PlanSlug          *string           `json:"planSlug"`
	Region            string            `json:"region"`
	ImageID           string            `json:"imageId"`
	ImageSlug         *string           `json:"imageSlug"`
	CredentialMode    string            `json:"credentialMode"`
	ServerID          string            `json:"serverId"`
	Labels            map[string]string `json:"labels"`
	IPv4              string            `json:"ipv4"`
	IPv6              string            `json:"ipv6"`
	KeyID             string            `json:"keyId"`
	CreatedAt         string            `json:"createdAt"`
	ExpiresAt         string            `json:"expiresAt"`
	DeleteRequestedAt string            `json:"deleteRequestedAt"`
	DeletedAt         string            `json:"deletedAt"`
	AbsenceConfirmed  *bool             `json:"absenceConfirmed"`
	Reserve           struct {
		Currency    string  `json:"currency"`
		HourlyUSD   string  `json:"hourlyUsd"`
		ReservedUSD string  `json:"reservedUsd"`
		MaxUSD      string  `json:"maxUsd"`
		ConsumedUSD *string `json:"consumedUsd"`
	} `json:"reserve"`
	LastError *string `json:"lastError"`
}

func (l ByokLease) ConfirmedDeleted() bool {
	return l.State == "deleted" && l.AbsenceConfirmed != nil && *l.AbsenceConfirmed
}

func (c *Client) CreateByokLease(ctx context.Context, spec ByokLeaseSpec, key string) (ByokLease, error) {
	return byokWrite(ctx, c, http.MethodPost, byokLeases, spec, key, spec.Password != "", byokLeaseResult(""))
}

func (c *Client) GetByokLease(ctx context.Context, id string) (ByokLease, error) {
	path, err := byokPath(byokLeases, id)
	if err != nil {
		return ByokLease{}, err
	}
	unpack := byokLeaseResult(id)
	result, err := fetchResponse(ctx, c, true, http.MethodGet, path, nil, nil, "", func(v byokWriteResponse[ByokLease]) error {
		if _, ok := unpack(v); !ok {
			return invalidResponse(http.MethodGet, "unexpected BYOC lease ID or missing state")
		}
		return nil
	})
	if err != nil {
		return ByokLease{}, err
	}
	return *result.Lease, nil
}

func (c *Client) ListByokLeases(ctx context.Context, state string) ([]ByokLease, error) {
	query := url.Values{}
	if state != "" {
		query.Set("state", state)
	}
	return listByok[ByokLease](ctx, c, byokLeases, query)
}

func (c *Client) DeleteByokLease(ctx context.Context, id, key string) (ByokLease, error) {
	path, err := byokPath(byokLeases, id)
	if err != nil {
		return ByokLease{}, err
	}
	return byokWrite(ctx, c, http.MethodDelete, path, nil, key, false, byokLeaseResult(id))
}

// ServerTime returns the API's current time from the Date header of the public catalog.
// The provider compares remote creation timestamps with this instead of the local clock.
// The public route needs no API permission, so a key that can create a lease but not list
// one can still establish the clock. A unique query forces a cache miss so Date is fresh.
func (c *Client) ServerTime(ctx context.Context) (time.Time, error) {
	query := url.Values{"t": []string{fmt.Sprint(time.Now().UnixNano())}}
	headers, err := c.request(ctx, false, http.MethodGet, "/v1/public/catalog/providers", query, nil, "", nil)
	if err != nil {
		return time.Time{}, err
	}
	if raw := headers.Get("Date"); raw != "" {
		if parsed, err := http.ParseTime(raw); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, errors.New("API response has no usable Date header")
}

func (c *Client) WaitByokLeaseRunning(ctx context.Context, id string) (ByokLease, error) {
	var last ByokLease
	err := c.poll(ctx, "BYOC lease "+id+" to reach running", func() (bool, error) {
		l, err := c.GetByokLease(ctx, id)
		if err != nil {
			return false, err
		}
		last = l
		switch l.State {
		case "failed", "deleting", "deleted", "overdue", "needs_attention":
			return false, fmt.Errorf("BYOC lease %s reached state %q", id, l.State)
		}
		return l.State == "running", nil
	})
	return last, err
}

func (c *Client) WaitByokLeaseDeleted(ctx context.Context, id string) error {
	return c.poll(ctx, "BYOC lease "+id+" to reach deleted with confirmed absence", func() (bool, error) {
		l, err := c.GetByokLease(ctx, id)
		if err != nil {
			return false, err
		}
		switch l.State {
		case "needs_attention":
			return false, fmt.Errorf("lease %s is halted with needs_attention and will not clear by retrying. Check the server in your provider account and contact PoolFuse support", id)
		case "failed":
			return false, fmt.Errorf("lease %s failed before deletion was confirmed", id)
		}
		return l.ConfirmedDeleted(), nil
	})
}

// idempotencyPayloadMismatch keeps the control-plane's fixed 409 detail even on
// a request that carried a password: the text names the refused key, never the
// request values (src/middleware/request-idempotency.ts), and the operator needs
// it to recover.
func idempotencyPayloadMismatch(api *APIError) bool {
	if api == nil || api.Status != http.StatusConflict {
		return false
	}
	return strings.Contains(strings.ToLower(api.Detail), "different request payload")
}

func byokPath(collection, id string) (string, error) {
	if id == "" || id == "." || id == ".." {
		return "", errors.New("invalid BYOC resource ID")
	}
	return collection + "/" + url.PathEscape(id), nil
}

type byokPage[T any] struct {
	Data       []T    `json:"data"`
	NextCursor string `json:"nextCursor"`
}

func listByok[T any](ctx context.Context, c *Client, path string, q url.Values) ([]T, error) {
	result := make([]T, 0)
	err := scanByok(ctx, c, path, q, func(item T) bool {
		result = append(result, item)
		return false
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func scanByok[T any](ctx context.Context, c *Client, path string, query url.Values, found func(T) bool) error {
	if query == nil {
		query = url.Values{}
	}
	query.Set("limit", "100")
	seen := map[string]bool{}
	for {
		page, err := fetchResponse(ctx, c, true, http.MethodGet, path, query, nil, "", func(v byokPage[T]) error {
			if v.Data == nil {
				return invalidResponse(http.MethodGet, "BYOC list response has no data array")
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, item := range page.Data {
			if found(item) {
				return nil
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		if seen[page.NextCursor] {
			return invalidResponse(http.MethodGet, "BYOC list returned a repeated cursor")
		}
		seen[page.NextCursor] = true
		query.Set("cursor", page.NextCursor)
	}
}

type byokWriteResponse[T any] struct {
	Data   *T `json:"data"`
	Lease  *T `json:"lease"`
	Errors []struct {
		Code string `json:"code"`
	} `json:"errors"`
	Meta struct {
		ApprovalID    string `json:"approvalId"`
		ApprovalURL   string `json:"approvalUrl"`
		CorrelationID string `json:"correlationId"`
	} `json:"meta"`
}

func byokData[T any](valid func(T) bool) func(byokWriteResponse[T]) (*T, bool) {
	return func(v byokWriteResponse[T]) (*T, bool) {
		return v.Data, v.Data != nil && valid(*v.Data)
	}
}

func byokLeaseResult(id string) func(byokWriteResponse[ByokLease]) (*ByokLease, bool) {
	return func(v byokWriteResponse[ByokLease]) (*ByokLease, bool) {
		l := v.Lease
		return l, l != nil && l.ID != "" && (id == "" || l.ID == id) && l.State != ""
	}
}

func byokWrite[T any](ctx context.Context, c *Client, method, path string, body any, key string, sensitive bool, unpack func(byokWriteResponse[T]) (*T, bool)) (T, error) {
	return replay(ctx, key, func(key string) (T, error) {
		var zero T
		result, err := fetchResponse(ctx, c, true, method, path, nil, body, key, func(v byokWriteResponse[T]) error {
			for _, issue := range v.Errors {
				if issue.Code == "key_policy_approval_pending" {
					// The envelope's meta carries the dashboard link the operator
					// needs (src/modules/key-policy/enforcement.ts). Surface it
					// verbatim so a Terraform user can approve without hunting.
					detail := "account owner approval required"
					if v.Meta.ApprovalURL != "" {
						detail += ": approve at " + v.Meta.ApprovalURL
					}
					if v.Meta.ApprovalID != "" {
						detail += " (approval ID " + v.Meta.ApprovalID + ")"
					}
					return &APIError{Status: http.StatusAccepted, Code: issue.Code, CorrelationID: v.Meta.CorrelationID,
						Detail: detail}
				}
			}
			if _, ok := unpack(v); !ok {
				return invalidResponse(method, "missing or unexpected BYOC operation response")
			}
			return nil
		})
		if err != nil {
			var api *APIError
			if sensitive && errors.As(err, &api) && api.Status >= 400 &&
				!idempotencyPayloadMismatch(api) {
				safe := *api
				safe.Detail = "API rejected the request containing credential information"
				err = &safe
			}
			return zero, err
		}
		value, _ := unpack(result)
		return *value, nil
	})
}
