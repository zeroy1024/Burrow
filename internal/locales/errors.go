package locales

import (
	"fmt"
)

// messageError keeps app-owned errors in the current language while
// retaining the original error chain for errors.Is and errors.As.
type messageError struct {
	message func() string
	cause   error
}

func (e *messageError) Error() string {
	if e.message == nil {
		return ""
	}
	return e.message()
}

func (e *messageError) Unwrap() error { return e.cause }

type multiMessageError struct {
	message func() string
	causes  []error
}

func (e *multiMessageError) Error() string {
	if e.message == nil {
		return ""
	}
	return e.message()
}

func (e *multiMessageError) Unwrap() []error { return e.causes }

type probeError int

func (probeError) Error() string { return "" }

func NewError(message func() string) error {
	return &messageError{message: message}
}

func Errorf(format func() string, args ...any) error {
	if format == nil {
		return &messageError{}
	}
	render := func() string { return fmt.Errorf(format(), args...).Error() }
	causes := extractWrappedCauses(format, args)
	if len(causes) > 1 {
		return &multiMessageError{message: render, causes: causes}
	}
	var cause error
	if len(causes) == 1 {
		cause = causes[0]
	}
	return &messageError{message: render, cause: cause}
}

// extractWrappedCauses uses placeholder errors with fmt.Errorf so Go's exact
// %w verb parsing determines wrapped causes without formatting args upfront.
func extractWrappedCauses(format func() string, args []any) []error {
	hasErr := false
	for _, arg := range args {
		if _, ok := arg.(error); ok {
			hasErr = true
			break
		}
	}
	if !hasErr {
		return nil
	}
	probeArgs := make([]any, len(args))
	for i, arg := range args {
		if _, ok := arg.(error); ok {
			probeArgs[i] = probeError(i)
		}
	}
	probed := fmt.Errorf(format(), probeArgs...)
	switch u := probed.(type) {
	case interface{ Unwrap() error }:
		if p, ok := u.Unwrap().(probeError); ok {
			return []error{args[int(p)].(error)}
		}
	case interface{ Unwrap() []error }:
		wrapped := u.Unwrap()
		causes := make([]error, 0, len(wrapped))
		for _, w := range wrapped {
			if p, ok := w.(probeError); ok {
				causes = append(causes, args[int(p)].(error))
			}
		}
		return causes
	}
	return nil
}
