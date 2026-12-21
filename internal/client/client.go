package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	weburl "github.com/nlnwa/whatwg-url/url"
)

const DefaultURL = "https://api.poolfuse.com"

var keyIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

type Client struct {
	origin, keyID, secret string
	http                  *http.Client
	pollInterval          time.Duration
}

func New(origin, keyID, secret string) (*Client, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" ||
		strings.Contains(origin, "#") || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("api_url must be an origin with no credentials, path, query, or fragment")
	}
	hostIP := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" &&
		(u.Hostname() == "localhost" || (hostIP != nil && hostIP.IsLoopback()))) {
		return nil, errors.New("api_url must use HTTPS or loopback HTTP")
	}
	if (keyID == "") != (secret == "") {
		return nil, errors.New("both api_key_id and api_secret are required for authenticated requests")
	}
	if keyID != "" && !keyIDPattern.MatchString(keyID) {
		return nil, errors.New("api_key_id must contain 1 to 128 ASCII letters, digits, underscores, or hyphens")
	}
	normalized, err := weburl.Parse(origin)
	if err != nil {
		return nil, errors.New("invalid api_url")
	}
	return &Client{
		origin: strings.TrimSuffix(normalized.Href(false), "/"),
		keyID:  keyID, secret: secret,
		http: &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		pollInterval: 500 * time.Millisecond,
	}, nil
}

type APIError struct {
	Status        int
	Code          string
	Detail        string
	CorrelationID string
	RetryAfter    time.Duration
	Settlement    *int64
	KeepUntil     json.RawMessage
	Ambiguous     bool
	// JSON reports that the body was a parseable PoolFuse JSON error envelope.
	// An HTML or proxy error page leaves this false.
	JSON bool
	// NotFound reports a typed resource-not-found: HTTP 404, a JSON envelope,
	// code not_found, and a detail that is not the router's route miss. Only
	// this kind of 404 means the resource is absent; see IsNotFound.
	NotFound bool
}

func (e *APIError) Error() string {
	message := e.Code + ": " + e.Detail
	if e.Status != 0 {
		message = fmt.Sprintf("%s (HTTP %d): %s", e.Code, e.Status, e.Detail)
	}
	if e.CorrelationID != "" {
		message += " (correlation ID " + e.CorrelationID + ")"
	}
	if e.RetryAfter > 0 && (e.Status == 429 || e.Status == 503) {
		message += " (retry after " + e.RetryAfter.String() + ")"
	}
	return message
}

// Identity returns the API origin and key id this client is configured for.
// They identify the tenant an idempotency key applies to.
func (c *Client) Identity() (origin, keyID string) {
	return c.origin, c.keyID
}

// OutcomeUnknown reports whether a write may have committed despite its error.
func OutcomeUnknown(err error) bool { return outcomeUnknown(err) }

// UnknownOutcomeKey returns the idempotency key of a write whose outcome is
// unknown, or "" for any other error. The key is what lets a caller name the
// request an operator must reconcile before retrying.
func UnknownOutcomeKey(err error) string {
	var recovery *unknownOutcome
	if errors.As(err, &recovery) {
		return recovery.key
	}
	return ""
}

// IsNotFound reports whether the API proved that the addressed resource is
// absent. A bare 404 is not proof: a proxy or CDN can answer 404 with HTML, and
// the router answers unknown paths with 404 {"errors":[{"code":"not_found",
// "detail":"Route not found"}]} (src/entrypoints/http-app.ts). Treating either
// as absence would erase a live, billable resource from Terraform state.
func IsNotFound(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.NotFound
}

// isJSONMediaType reports whether Content-Type names a JSON body, including the
// +json suffix media types.
func isJSONMediaType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType == "" {
		return false
	}
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

// resourceNotFound classifies a decoded error envelope. It rejects the router's
// "Route not found" answer (http-app.ts exits with the same not_found code) and
// any non-JSON body, so only a real resource miss is absence.
func resourceNotFound(status int, envelope bool, code, detail string) bool {
	if status != http.StatusNotFound || !envelope || code != "not_found" {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(detail))
	return lower != "route not found" && !strings.HasPrefix(lower, "route not found ")
}

func outcomeUnknown(err error) bool {
	var recovery *unknownOutcome
	if errors.As(err, &recovery) {
		return true
	}
	var api *APIError
	return errors.As(err, &api) && api.Ambiguous
}

type unknownOutcome struct {
	key   string
	cause error
}

func (e *unknownOutcome) Error() string {
	return fmt.Sprintf("outcome unknown for idempotency key %s: %v", e.key, e.cause)
}

func (e *unknownOutcome) Unwrap() error { return e.cause }

type envelope[T any] struct {
	Data *T              `json:"data"`
	Meta json.RawMessage `json:"meta"`
}

func fetch[T any](ctx context.Context, c *Client, signed bool, method, path string, q url.Values, body any, key string) (T, json.RawMessage, error) {
	result, err := fetchResponse(ctx, c, signed, method, path, q, body, key, func(result envelope[T]) error {
		if result.Data == nil {
			return invalidResponse(method, "API response has no data")
		}
		return nil
	})
	if err != nil {
		var zero T
		return zero, nil, err
	}
	return *result.Data, result.Meta, nil
}

func invalidResponse(method, detail string) error {
	return &APIError{Code: "invalid_response", Detail: detail, Ambiguous: mutating(method)}
}

func fetchResponse[T any](ctx context.Context, c *Client, signed bool, method, path string, q url.Values, body any, key string, validate func(T) error) (T, error) {
	var zero T
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return zero, fmt.Errorf("encode API request: %w", err)
		}
	}

	for attempt := 0; ; attempt++ {
		var result T
		_, err := c.request(ctx, signed, method, path, q, raw, key, &result)
		if err == nil {
			err = validate(result)
			if err == nil {
				return result, nil
			}
		}

		var api *APIError
		if method != http.MethodGet || attempt == 2 || !errors.As(err, &api) || !retryRead(api) {
			return zero, err
		}
		delay := api.RetryAfter
		if delay <= 0 {
			delay = time.Duration(attempt+1) * 250 * time.Millisecond
		}
		if delay > 5*time.Second {
			return zero, err
		}
		if err := sleep(ctx, delay); err != nil {
			return zero, err
		}
	}
}

func retryRead(e *APIError) bool {
	return e.Code == "transport_error" || e.Code == "request_in_progress" ||
		(e.Status == 503 && e.RetryAfter > 0) ||
		(e.Status == 429 && !strings.Contains(e.Code, "quota") && !strings.Contains(e.Code, "limit_exceeded"))
}

func (c *Client) request(ctx context.Context, signed bool, method, path string, q url.Values, body []byte, key string, out any) (http.Header, error) {
	target := c.origin + path
	if len(q) != 0 {
		target += "?" + q.Encode()
	}
	targetURL, err := weburl.Parse(target)
	if err != nil {
		return nil, errors.New("invalid API request URL")
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL.Href(false), bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid API request")
	}
	// The provider owns write replay. Prevent net/http from retrying a request with an empty body.
	if mutating(method) {
		req.GetBody = nil
		if req.Body == http.NoBody {
			req.Body = io.NopCloser(bytes.NewReader(nil))
		}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Correlation-Id", uuid.NewString())
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if signed {
		if c.keyID == "" {
			return nil, errors.New("this operation requires api_key_id and api_secret or their environment variables")
		}
		req.Header.Set("X-Tenant-Id", c.keyID)
		req.Header.Set("X-Timestamp", strconv.FormatInt(time.Now().UnixMilli(), 10))
		in, err := signInput(method, req.URL.String(), req.Header, body)
		if err != nil {
			return nil, errors.New("could not canonicalize API request")
		}
		req.Header.Set("X-Signature", signature(c.secret, in.canonical))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		detail := "could not complete API request"
		if ctx.Err() != nil {
			detail = ctx.Err().Error()
		}
		return nil, &APIError{Code: "transport_error", Detail: detail, Ambiguous: mutating(method)}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, c.decodeError(method, resp)
	}
	if out != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
			return nil, &APIError{Status: resp.StatusCode, Code: "invalid_response", Detail: "could not decode API response", Ambiguous: mutating(method)}
		}
	}
	return resp.Header, nil
}

func (c *Client) decodeError(method string, resp *http.Response) *APIError {
	type item struct {
		Code    string `json:"code"`
		Detail  string `json:"detail"`
		Message string `json:"message"`
	}
	var env struct {
		Errors []item `json:"errors"`
		Error  item   `json:"error"`
		Meta   struct {
			CorrelationID string          `json:"correlationId"`
			Settlement    *int64          `json:"settlementMicros"`
			KeepUntil     json.RawMessage `json:"keepUntil"`
		} `json:"meta"`
	}
	envelope := isJSONMediaType(resp.Header.Get("Content-Type"))
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env); err != nil {
		envelope = false
	}
	entry := env.Error
	if len(env.Errors) != 0 {
		entry = env.Errors[0]
	}
	code, detail := entry.Code, entry.Detail
	if code == "" {
		code = "api_error"
	}
	if detail == "" {
		detail = entry.Message
	}
	if detail == "" {
		detail = http.StatusText(resp.StatusCode)
	}
	structured := envelope && (len(env.Errors) != 0 || env.Error.Code != "" || env.Error.Message != "")
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		code, detail = "redirect_refused", "API redirect refused"
	}
	ambiguous := mutating(method) && (resp.StatusCode >= 500 || code == "request_in_progress" ||
		(method == http.MethodDelete && code == "conflict" && strings.Contains(detail, "termination was dispatched")))
	if c.secret != "" {
		code = strings.ReplaceAll(code, c.secret, "[REDACTED]")
		detail = strings.ReplaceAll(detail, c.secret, "[REDACTED]")
		env.Meta.CorrelationID = strings.ReplaceAll(env.Meta.CorrelationID, c.secret, "[REDACTED]")
	}
	return &APIError{
		Status: resp.StatusCode, Code: code, Detail: detail, CorrelationID: env.Meta.CorrelationID,
		RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()), Settlement: env.Meta.Settlement,
		KeepUntil: env.Meta.KeepUntil, Ambiguous: ambiguous,
		JSON: structured, NotFound: resourceNotFound(resp.StatusCode, structured, code, detail),
	}
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds >= 0 && seconds < float64(math.MaxInt64)/float64(time.Second) {
		return time.Duration(seconds * float64(time.Second))
	}
	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return date.Sub(now)
	}
	return 0
}

func sleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// WriteKey namespaces a stable caller-owned identity in UUID-v4 wire format.
func WriteKey(parts ...string) string {
	raw, _ := json.Marshal(parts)
	hash := sha256.Sum256(raw)
	var id uuid.UUID
	copy(id[:], hash[:])
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return id.String()
}

func (c *Client) WriteKey(parts ...string) string {
	return WriteKey(append([]string{c.origin}, parts...)...)
}
