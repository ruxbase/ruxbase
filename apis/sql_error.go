package apis

import (
	"bufio"
	"errors"
	"io"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/jackc/pgx/v5/pgconn"
)

// sqlFailure returns a 400 error of the SQL RPC and table gateway endpoints.
//
// The database error text is returned only to the superusers. It is always kept
// in the request log. A database outage is answered with 503.
func sqlFailure(e *core.RequestEvent, message string, err error) error {
	var clientErr *core.ClientError
	if e.HasSuperuserAuth() || errors.As(err, &clientErr) || errors.Is(err, core.ErrTableFilterUnsupported) {
		return writeError(err, e.BadRequestError(message+": "+err.Error(), err))
	}

	return writeError(err, e.BadRequestError(message+".", err))
}

// rpcFailure is like sqlFailure but it also returns the message of an exception
// that the function raised on purpose (RAISE EXCEPTION without its own code).
func rpcFailure(e *core.RequestEvent, err error) error {
	var pgErr *pgconn.PgError
	if !e.HasSuperuserAuth() && errors.As(err, &pgErr) && pgErr.Code == raiseExceptionCode {
		// never the detail, hint or context of the error
		return e.BadRequestError(pgErr.Message, err)
	}

	return sqlFailure(e, "Function execution failed", err)
}

const raiseExceptionCode = "P0001"

// rpcArguments reads the function arguments from the request body.
// An empty body, also of an unknown length, means no arguments.
func rpcArguments(e *core.RequestEvent) (map[string]any, error) {
	args := map[string]any{}

	if e.Request.ContentLength < 0 {
		body := bufio.NewReader(e.Request.Body)
		if _, err := body.Peek(1); errors.Is(err, io.EOF) {
			return args, nil
		}
		e.Request.Body = struct {
			io.Reader
			io.Closer
		}{body, e.Request.Body}
	}

	err := e.BindBody(&args)

	return args, err
}
