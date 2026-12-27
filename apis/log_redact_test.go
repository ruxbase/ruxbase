package apis

import (
	"strings"
	"testing"
)

func TestRedactURL(t *testing.T) {
	// every value that must disappear contains "LEAK"
	const jwt = "eyJhbGciOiJIUzI1NiJ9" + ".eyJMRUFLIjoxfQ" + ".LEAKsignature"
	hidden := []string{
		"/a?token=LEAK",
		"/a?password=abc?LEAK",
		"/a?x=1&password=abc?LEAK&y=2",
		"/a?X-Amz-Signature=LEAK&X-Amz-Credential=LEAK",
		"/a?sig=LEAK&jwt=LEAK&pwd=LEAK&pass=LEAK&otp=LEAK",
		"/a?x-api-key=LEAK&api-key=LEAK&API_KEY=LEAK",
		"/a?next=https%3A%2F%2Fh%2Fp%3Ftoken%3DLEAK",
		"/a?next=https%253A%252F%252Fh%252Fp%253Ftoken%253DLEAK",
		"/a?next=https://h/p?token=LEAK",
		"https://app/callback?code=LEAK&state=x",
		"https://app/callback?state=x&code=LEAK",
		"https://app/#/reset?token=LEAK",
		"https://app/#access_token=LEAK",
		"/_/#/auth/confirm-password-reset/" + jwt,
		"/confirm-verification/" + jwt,
		"/a?value=" + jwt,
		"/a?code_verifier=LEAK&Code-Verifier=LEAK",
		"/a?k=rx_svc_LEAK",
		"/a?x=1&k=rx%5Fsvc%5FLEAK",
		"/a?next=%2Fp%3Fk%3Drx_svc_LEAK",
	}
	for _, raw := range hidden {
		if result := redactURL(raw); strings.Contains(result, "LEAK") {
			t.Errorf("%q is logged as %q", raw, result)
		}
	}

	kept := []string{
		"/a",
		"/a?code=12&page=2",
		"/a?q=what?&filter=(title='a=b')&sort=-created",
		"/a?next=%2Fdashboard%3Ftab%3D2&passenger=ann&sigma=1",
		"/api/collections/posts/records/abc123#section?x=1",
	}
	for _, raw := range kept {
		if result := redactURL(raw); result != raw {
			t.Errorf("%q was changed to %q", raw, result)
		}
	}
}

func TestRedactURLBoundsNestedValues(t *testing.T) {
	raw := "/a?next=" + strings.Repeat("x?a=", 100_000) + "&token=LEAK"
	if result := redactURL(raw); strings.Contains(result, "LEAK") {
		t.Error("the token after a deeply nested value was logged")
	}
}
