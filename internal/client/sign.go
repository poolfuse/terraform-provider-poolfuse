package client

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	weburl "github.com/nlnwa/whatwg-url/url"
)

type signingInput struct {
	path, query, body, bodyHash, canonical string
}

func signInput(method, rawURL string, headers http.Header, body []byte) (signingInput, error) {
	u, err := weburl.Parse(rawURL)
	if err != nil {
		return signingInput{}, err
	}
	method = strings.ToUpper(method)
	var selected []string
	for _, name := range []string{"idempotency-key", "x-mcbp-integrated-sale-change-id", "x-mcbp-release-dispatch-owner", "x-tenant-id"} {
		value := headerValue(headers, name)
		if name == "idempotency-key" && !mutating(method) {
			continue
		}
		if value != "" || name == "x-tenant-id" {
			selected = append(selected, name+":"+value)
		}
	}
	in := signingInput{path: u.Pathname(), query: u.Search()}
	if method != http.MethodGet && method != http.MethodHead && len(body) != 0 {
		in.body = canonicalJSON(body)
		in.bodyHash = shaHex(in.body)
	}
	in.canonical = strings.Join([]string{
		method, in.path + in.query, headerValue(headers, "x-timestamp"),
		strings.Join(selected, "\n"), in.bodyHash, "",
	}, "\n")
	return in, nil
}

func mutating(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func headerValue(headers http.Header, name string) string {
	values := headers.Values(name)
	trimmed := make([]string, len(values))
	for i, value := range values {
		trimmed[i] = strings.Trim(value, " \t\r\n")
	}
	return strings.Join(trimmed, ", ")
}

func shaHex(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func signature(secret, canonical string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

func canonicalJSON(raw []byte) string {
	var value any
	text := strings.ToValidUTF8(string(raw), "\uFFFD")
	// Decode numeric literals separately so overflow follows JSON.parse/JSON.stringify.
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	if !json.Valid([]byte(text)) || decoder.Decode(&value) != nil {
		value = text
	}
	var out strings.Builder
	appendJSON(&out, value)
	return out.String()
}

func appendJSON(out *strings.Builder, value any) {
	switch v := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		slices.SortFunc(keys, func(a, b string) int {
			return slices.Compare(utf16.Encode([]rune(a)), utf16.Encode([]rune(b)))
		})
		out.WriteByte('{')
		for i, key := range keys {
			if i != 0 {
				out.WriteByte(',')
			}
			appendJSONString(out, key)
			out.WriteByte(':')
			appendJSON(out, v[key])
		}
		out.WriteByte('}')
	case []any:
		out.WriteByte('[')
		for i, item := range v {
			if i != 0 {
				out.WriteByte(',')
			}
			appendJSON(out, item)
		}
		out.WriteByte(']')
	case string:
		appendJSONString(out, v)
	case json.Number:
		number, _ := strconv.ParseFloat(v.String(), 64)
		switch {
		case math.IsInf(number, 0), math.IsNaN(number):
			out.WriteString("null")
		case number == 0:
			out.WriteByte('0')
		default:
			raw, _ := json.Marshal(number)
			out.Write(raw)
		}
	case bool:
		out.WriteString(strconv.FormatBool(v))
	case nil:
		out.WriteString("null")
	}
}

func appendJSONString(out *strings.Builder, value string) {
	const hexDigits = "0123456789abcdef"
	out.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case '\b':
			out.WriteString("\\b")
		case '\f':
			out.WriteString("\\f")
		case '\n':
			out.WriteString("\\n")
		case '\r':
			out.WriteString("\\r")
		case '\t':
			out.WriteString("\\t")
		default:
			if r < 32 {
				out.WriteString("\\u00")
				out.WriteByte(hexDigits[r>>4])
				out.WriteByte(hexDigits[r&15])
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
}
