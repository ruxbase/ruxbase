package apis

import (
	"errors"

	"github.com/AbdullahZaher/ruxbase/core"
)

// sqlFailure returns a 400 error of the SQL RPC and table gateway endpoints.
//
// The database error text is returned only to the superusers. It is always kept
// in the request log.
func sqlFailure(e *core.RequestEvent, message string, err error) error {
	var clientErr *core.ClientError
	if e.HasSuperuserAuth() || errors.As(err, &clientErr) || errors.Is(err, core.ErrTableFilterUnsupported) {
		return e.BadRequestError(message+": "+err.Error(), err)
	}

	return e.BadRequestError(message+".", err)
}
