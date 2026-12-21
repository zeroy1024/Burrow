package desktop

// Error is a localizable host code.
type Error string

func (e Error) Error() string { return string(e) }
