package client

import (
	"crypto/hmac"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

type vectorRequest struct {
	Method  string
	URL     string
	Headers [][2]string
	Body    struct{ UTF8Text string }
}

func (r vectorRequest) header() http.Header {
	headers := make(http.Header)
	for _, entry := range r.Headers {
		headers.Add(strings.TrimSpace(entry[0]), entry[1])
	}
	return headers
}

func (r vectorRequest) signing(method string) (signingInput, error) {
	return signInput(method, r.URL, r.header(), []byte(r.Body.UTF8Text))
}

type rejection struct {
	Status       int
	Code, Detail string
}

func TestTenantHMACVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/tenant-hmac-vectors.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	const fixtureDigest = "d80b856836f777bc61ffa98b1ef3b0bc6036b1e47fd68596fb687e7f78e5c74d"
	if shaHex(string(raw)) != fixtureDigest {
		t.Fatal("tenant HMAC fixture differs from the pinned contract")
	}
	var fixture struct {
		Credential               struct{ KeyID, Secret string }
		TimestampSkewToleranceMs int64
		Vectors                  []struct {
			Name, Outcome string
			Request       vectorRequest
			Signed        *vectorRequest
			Expected      struct {
				NormalizedPath, NormalizedQuery, CanonicalBodyText, BodyHashHex, CanonicalRequest, SignatureHex string
				Rejection                                                                                       rejection
			}
		}
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, v := range fixture.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			signingRequest := v.Request
			if v.Signed != nil {
				signingRequest = *v.Signed
			}
			parts, err := signingRequest.signing(v.Request.Method)
			if err != nil {
				t.Fatal(err)
			}
			want := v.Expected
			for _, part := range []struct{ name, got, want string }{
				{"path", parts.path, want.NormalizedPath}, {"query", parts.query, want.NormalizedQuery},
				{"body", parts.body, want.CanonicalBodyText}, {"body hash", parts.bodyHash, want.BodyHashHex},
				{"canonical request", parts.canonical, want.CanonicalRequest},
			} {
				if part.got != part.want {
					t.Errorf("%s\ngot  %q\nwant %q", part.name, part.got, part.want)
				}
			}
			got := signature(fixture.Credential.Secret, parts.canonical)
			if (got == want.SignatureHex) == (v.Name == "tampered-signature-rejected") {
				t.Errorf("signature %s, fixture %s", got, want.SignatureHex)
			}

			const fixedNow = int64(1750000000000)
			result := checkVectorRequest(t, v.Request, want.SignatureHex, fixture.Credential.KeyID,
				fixture.Credential.Secret, fixedNow, fixture.TimestampSkewToleranceMs)
			if result != want.Rejection || (result.Status == 0) != (v.Outcome == "accept") {
				t.Errorf("verification %+v, want %+v (%s)", result, want.Rejection, v.Outcome)
			}
		})
	}
}

// The test verifier exercises the published rejection cases offline.
func checkVectorRequest(t *testing.T, r vectorRequest, wireSignature, id, secret string, now, tolerance int64) rejection {
	t.Helper()
	stamp := headerValue(r.header(), "x-timestamp")
	ms, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil || !regexp.MustCompile(`^[1-9][0-9]{0,15}$`).MatchString(stamp) || ms > 1<<53-1 {
		return rejection{401, "unauthorized", "Invalid timestamp"}
	}
	if ms < now-tolerance || ms > now+tolerance {
		return rejection{401, "unauthorized", "Request timestamp expired"}
	}
	in, err := r.signing(r.Method)
	if err != nil {
		t.Fatal(err)
	}
	if headerValue(r.header(), "x-tenant-id") != id ||
		!hmac.Equal([]byte(signature(secret, in.canonical)), []byte(wireSignature)) {
		return rejection{403, "forbidden", "Authentication failed"}
	}
	return rejection{}
}
