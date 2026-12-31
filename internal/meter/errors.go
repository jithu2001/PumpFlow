package meter

import (
	"errors"
	"fmt"
)

// ValidationError contains a message intentionally safe to show to clients.
// Infrastructure errors must never be converted into this type.
type ValidationError struct{ cause error }

func (e *ValidationError) Error() string { return e.cause.Error() }
func (e *ValidationError) Unwrap() error { return e.cause }

func invalid(message string) error { return &ValidationError{cause: errors.New(message)} }
func invalidf(format string, args ...any) error {
	return &ValidationError{cause: fmt.Errorf(format, args...)}
}
