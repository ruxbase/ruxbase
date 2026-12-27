package apis

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/AbdullahZaher/ruxbase/core"
)

const (
	redactedValue = "REDACTED"

	// maxNestedURLs is how many levels of URLs inside values are inspected.
	maxNestedURLs = 3
)

var (
	jwtPattern   = regexp.MustCompile(`eyJ[\w-]*\.[\w-]*\.[\w-]*`)
	statePattern = regexp.MustCompile(`[?&;#]state=`)
)

// redactURL hides the credentials of a request address before it is logged:
// the values of the credential parameters of the query and fragment, also of a
// URL inside a value, and anything that looks like a JWT.
// Everything else is kept as is.
func redactURL(raw string) string {
	return jwtPattern.ReplaceAllString(redactParams(raw, 0), redactedValue)
}

func redactParams(raw string, depth int) string {
	start := strings.IndexAny(raw, "?#")
	if start < 0 {
		return raw
	}

	// the OAuth2 authorization code is a credential on the redirect and callback
	// addresses ("code" is otherwise a common application parameter)
	redactCode := strings.Contains(raw, "oauth2-redirect") || statePattern.MatchString(raw)

	var result strings.Builder
	result.Grow(len(raw))
	result.WriteString(raw[:start+1])

	for rest := raw[start+1:]; ; {
		end := paramEnd(rest)
		param := rest[:end]

		name, value, hasValue := strings.Cut(param, "=")
		if hasValue && value != "" && (isCredentialParam(name, redactCode) || isServiceKey(value) || hasNestedCredential(value, depth)) {
			param = name + "=" + redactedValue
		}
		result.WriteString(param)

		if end == len(rest) {
			return result.String()
		}
		result.WriteByte(rest[end])
		rest = rest[end+1:]
	}
}

// paramEnd returns the length of the first parameter of s.
//
// A "?" ends only a part without a value (the route of a fragment), because
// inside a value it is a regular character.
func paramEnd(s string) int {
	hasValue := false
	for i := range len(s) {
		switch s[i] {
		case '&', ';', '#':
			return i
		case '?':
			if !hasValue {
				return i
			}
		case '=':
			hasValue = true
		}
	}
	return len(s)
}

// hasNestedCredential reports whether the value is an address with credentials.
func hasNestedCredential(value string, depth int) bool {
	decoded, err := url.QueryUnescape(value)
	if err != nil {
		decoded = value
	}

	isAddress := strings.ContainsAny(decoded, "?#")
	if decoded == value && !isAddress {
		return false
	}

	// too deep to inspect
	if depth == maxNestedURLs {
		return true
	}

	if isAddress && redactParams(decoded, depth+1) != decoded {
		return true
	}

	return decoded != value && hasNestedCredential(decoded, depth+1)
}

// isServiceKey reports whether the value is a service account key.
func isServiceKey(value string) bool {
	if unescaped, err := url.QueryUnescape(value); err == nil {
		value = unescaped
	}
	return strings.HasPrefix(value, core.ServiceApiKeyPrefixHeader)
}

func isCredentialParam(name string, redactCode bool) bool {
	if unescaped, err := url.QueryUnescape(name); err == nil {
		name = unescaped
	}
	name = strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(name))

	switch name {
	case "authorization", "sig", "jwt", "pwd", "pass", "otp", "codeverifier":
		return true
	case "code":
		return redactCode
	}

	for _, part := range []string{"token", "secret", "password", "passwd", "signature", "credential", "apikey"} {
		if strings.Contains(name, part) {
			return true
		}
	}

	return false
}
