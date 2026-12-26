package apis

import (
	"net/url"
	"strings"
)

const redactedValue = "REDACTED"

// redactURL hides the values of the query and fragment parameters that carry
// credentials, before a request address is logged. Everything else is kept as is.
func redactURL(raw string) string {
	// the OAuth2 authorization code is a credential only on the redirect endpoint
	// ("code" is otherwise a common application parameter)
	redactCode := strings.Contains(raw, "oauth2-redirect")

	var result strings.Builder
	result.Grow(len(raw))

	start := strings.IndexAny(raw, "?#")
	if start < 0 {
		return raw
	}
	result.WriteString(raw[:start+1])

	for rest := raw[start+1:]; ; {
		end := strings.IndexAny(rest, "&;?#")
		param := rest
		if end >= 0 {
			param = rest[:end]
		}

		name, value, hasValue := strings.Cut(param, "=")
		if hasValue && value != "" && isCredentialParam(name, redactCode) {
			param = name + "=" + redactedValue
		}
		result.WriteString(param)

		if end < 0 {
			return result.String()
		}
		result.WriteByte(rest[end])
		rest = rest[end+1:]
	}
}

func isCredentialParam(name string, redactCode bool) bool {
	if unescaped, err := url.QueryUnescape(name); err == nil {
		name = unescaped
	}
	name = strings.ToLower(name)

	switch name {
	case "apikey", "api_key", "authorization", "signature":
		return true
	case "code":
		return redactCode
	}

	return strings.Contains(name, "token") || strings.Contains(name, "secret") || strings.Contains(name, "password")
}
