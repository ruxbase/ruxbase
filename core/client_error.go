package core

import "fmt"

// ClientError is a failure with a message written for the API caller.
//
// The SQL RPC and table gateway endpoints return only such messages to the
// non-superusers, because the other errors can contain database details.
type ClientError struct{ message string }

func (e *ClientError) Error() string { return e.message }

func newClientError(format string, args ...any) error {
	return &ClientError{message: fmt.Sprintf(format, args...)}
}
