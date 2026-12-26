package provider

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	leaseMinTTLSeconds = int64(300)
	leaseMaxTTLSeconds = int64(2592000)
)

// stringAlias is one alternative attribute name for a canonical field, matching
// hcloud_server / digitalocean_droplet spellings.
type stringAlias struct {
	name  string
	value types.String
}

func isSetString(v types.String) bool {
	return !v.IsNull() && !v.IsUnknown() && v.ValueString() != ""
}

// pickCanonical resolves a canonical attribute from its configured value and
// any set aliases. Several aliases, or an alias that disagrees with the
// canonical attribute, is a conflicting configuration and never a silent pick.
func pickCanonical(canonical types.String, aliases ...stringAlias) (types.String, error) {
	set := make([]stringAlias, 0, len(aliases))
	for _, alias := range aliases {
		if isSetString(alias.value) {
			set = append(set, alias)
		}
	}
	if len(set) > 1 {
		names := make([]string, 0, len(set))
		for _, alias := range set {
			names = append(names, alias.name)
		}
		return types.StringNull(), fmt.Errorf("Conflicting aliases: %s are all set. Use exactly one of them.",
			strings.Join(names, ", "))
	}
	if len(set) == 1 {
		if isSetString(canonical) && canonical.ValueString() != set[0].value.ValueString() {
			return types.StringNull(), fmt.Errorf("Conflict: %q and %q are both set to different values. Set only one of them.",
				canonical.ValueString(), set[0].value.ValueString())
		}
		return set[0].value, nil
	}
	return canonical, nil
}

// aliasPaths names the attributes for a diagnostic summary.
func aliasPaths(aliases ...stringAlias) string {
	names := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		names = append(names, alias.name)
	}
	return strings.Join(names, ", ")
}

// parseLeaseTTL accepts Go duration strings such as "3h", "90m" or "1h30m" and
// returns whole seconds inside the lease API's bounds (api/openapi.yaml
// ByokLeaseCreateRequest: ttlSeconds minimum 300, maximum 2592000).
func parseLeaseTTL(value string) (int64, error) {
	duration, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("ttl must be a duration string such as \"3h\", \"90m\" or \"1h30m\": %w", err)
	}
	if duration <= 0 || duration%time.Second != 0 {
		return 0, fmt.Errorf("ttl must be a positive whole number of seconds, got %q", value)
	}
	seconds := int64(duration / time.Second)
	if seconds < leaseMinTTLSeconds || seconds > leaseMaxTTLSeconds {
		return 0, fmt.Errorf("ttl must be between 5 minutes (300s) and 30 days (720h), got %q (%ds)", value, seconds)
	}
	return seconds, nil
}

// leaseLabelProblem mirrors the lease label rules the API enforces
// (api/openapi.yaml ByokLeaseCreateRequest labels; src/modules/byok/schemas.ts
// leaseLabelsSchema): at most 10 labels, keys of 1–32 lowercase letters, digits,
// underscores or hyphens starting with a letter or digit and never "mcbp…", and
// values of at most 63 lowercase letters, digits, underscores or hyphens.
func leaseLabelProblem(labels map[string]string) error {
	if len(labels) > 10 {
		return fmt.Errorf("labels accepts at most 10 entries, got %d", len(labels))
	}
	for key, value := range labels {
		if key == "" || len(key) > 32 {
			return fmt.Errorf("label key %q must contain 1–32 characters", key)
		}
		if !isLabelAlnum(key[0]) {
			return fmt.Errorf("label key %q must start with a lowercase letter or digit", key)
		}
		if strings.HasPrefix(key, "mcbp") {
			return fmt.Errorf("label key %q is reserved: keys cannot start with \"mcbp\"", key)
		}
		for _, r := range key {
			if !isLabelByte(byte(r)) {
				return fmt.Errorf("label key %q uses %q; use lowercase letters, digits, underscores or hyphens", key, r)
			}
		}
		if len(value) > 63 {
			return fmt.Errorf("label %q value is %d characters; the API accepts at most 63", key, len(value))
		}
		for _, r := range value {
			if !isLabelByte(byte(r)) {
				return fmt.Errorf("label %q value uses %q; use lowercase letters, digits, underscores or hyphens", key, r)
			}
		}
	}
	return nil
}

func isLabelAlnum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

func isLabelByte(c byte) bool {
	return isLabelAlnum(c) || c == '_' || c == '-'
}

// generatedHostname names a lease whose hostname was omitted. The API accepts
// an omitted hostname but does not return the one it generated, so the provider
// must choose a concrete value to keep state known after apply.
func generatedHostname() string {
	return "monovps-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
}
