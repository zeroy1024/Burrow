package desktop

import (
	"errors"

	"github.com/zeroy1024/Burrow/sdk/contract"
)

// Error is a localizable host code. Never expose raw network errors over RPC.
type Error string

func (e Error) Error() string { return string(e) }
func EncodeError(err error) *Failure {
	if err == nil {
		return nil
	}
	var code Error
	if errors.As(err, &code) {
		return &Failure{Code: string(code)}
	}
	f := contract.EncodeError(err)
	return &Failure{Code: string(f.Code), Args: f.Args}
}
