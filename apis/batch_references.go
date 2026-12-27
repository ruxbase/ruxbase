package apis

// ruxbase: the errors of the relations that are rejected at commit

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"github.com/AbdullahZaher/ruxbase/tools/router"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// rejectedReferences is the error of a commit that the core rejects because of
// the relations of records.
type rejectedReferences interface {
	error
	RejectedRecordIds() []string
}

// rejectedReferencesError reports a rejected commit of the batch under the
// request that wrote the record, like the other errors of a request.
func (p *batchProcessor) rejectedReferencesError(err error) error {
	var rejected rejectedReferences
	if !errors.As(err, &rejected) {
		return err
	}

	ids := rejected.RejectedRecordIds()
	for i, result := range p.results {
		if !slices.Contains(ids, resultRecordId(result)) {
			continue
		}
		return validation.Errors{
			"requests": validation.Errors{
				strconv.Itoa(i): &BatchResponseError{
					code:    "batch_request_failed",
					message: "Batch request failed.",
					err:     router.NewBadRequestError("Failed to save record.", err),
				},
			},
		}
	}

	return err // eg. a record written by a hook
}

// resultRecordId returns the id of the record in the response body.
func resultRecordId(result *BatchRequestResult) string {
	raw, ok := result.Body.(types.JSONRaw)
	if !ok {
		return ""
	}
	var body struct {
		Id string `json:"id"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return ""
	}
	return body.Id
}
