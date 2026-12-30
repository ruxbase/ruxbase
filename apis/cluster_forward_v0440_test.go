package apis

import (
	"encoding/json"
	"net/http"
)

// ExecuteForwardedRequestForTest marshals a forwardedRequest using the exact
// cluster-forward wire struct and dispatches it through executeForwardedRequest.
func ExecuteForwardedRequestForTest(method, url string, headers http.Header, body []byte, remoteAddr string, waitMillis int64, mux http.Handler) (int, http.Header, []byte, error) {
	fwd := forwardedRequest{
		Method:     method,
		URL:        url,
		Headers:    headers.Clone(),
		Body:       body,
		RemoteAddr: remoteAddr,
		WaitMillis: waitMillis,
	}
	raw, err := json.Marshal(fwd)
	if err != nil {
		return 0, nil, nil, err
	}
	resp, err := executeForwardedRequest(func() (http.Handler, error) {
		return mux, nil
	}, string(raw))
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.Status, resp.Headers, resp.Body, nil
}
