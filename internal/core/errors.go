package core

import "fmt"

// ErrorKind categorizes domain failures for transport mapping.
type ErrorKind int

const (
	ErrInvalid ErrorKind = iota + 1
	ErrNotFound
	ErrConflict
	ErrCorrupt
	ErrInternal
)

// Error represents a structured domain error with a user-facing message.
type Error struct {
	Kind    ErrorKind
	Message string
}

// Error returns the human-readable failure message.
func (e *Error) Error() string {
	return e.Message
}

// NewError constructs a structured domain error for cross-package callers.
func NewError(kind ErrorKind, format string, args ...any) *Error {
	return &Error{
		Kind:    kind,
		Message: fmt.Sprintf(format, args...),
	}
}

func newErr(kind ErrorKind, format string, args ...any) *Error {
	return NewError(kind, format, args...)
}
