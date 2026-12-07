// Package errcode provides pure-stdlib structured error codes and localizable
// text values with a pluggable runtime formatter hook.
package errcode

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
)

// Code identifies a localizable domain error or message key.
type Code string

// Formatter resolves a Code and optional ICU named arguments into a localized
// string or printf template for the active locale.
type Formatter func(code Code, args map[string]any) string

var activeFormatter atomic.Pointer[Formatter]

// SetFormatter installs the process-wide formatter used by Error.Error and
// Text.String. Passing nil clears the formatter and restores deterministic
// fallback formatting.
func SetFormatter(fn Formatter) {
	if fn == nil {
		activeFormatter.Store(nil)
		return
	}
	f := fn
	activeFormatter.Store(&f)
}

func currentFormatter() Formatter {
	p := activeFormatter.Load()
	if p == nil {
		return nil
	}
	return *p
}

// Error is a structured, localizable domain error with no UI or i18n runtime
// dependencies. Its Error() string is evaluated dynamically on each call so it
// follows runtime locale switches when a Formatter is registered.
type Error struct {
	Code       Code
	Args       map[string]any
	FormatArgs []any
	Err        error
	Extra      []error
	Fallback   string

	detailFormat string
	detailArgs   []any
}

// New returns an error backed by a static Code.
func New(code Code) error {
	return &Error{Code: code}
}

// Named returns an error backed by a parameterized Code with alternating
// placeholder name and value pairs. Non-string keys and dangling trailing keys
// are ignored.
func Named(code Code, kv ...any) error {
	return &Error{
		Code: code,
		Args: parseNamedArgs(kv),
	}
}

// Wrap returns an error backed by code wrapping err. If err is nil, Wrap
// behaves like New(code).
func Wrap(code Code, err error) error {
	return &Error{
		Code: code,
		Err:  err,
	}
}

// Wrapf returns an error backed by code with additional detail formatted via
// format and args. Any %w verbs in format are preserved in the unwrap chain
// without eagerly formatting the underlying errors.
func Wrapf(code Code, format string, args ...any) error {
	e := &Error{
		Code:         code,
		detailFormat: format,
		detailArgs:   slices.Clone(args),
	}
	if format != "" {
		assignCauses(e, extractWrappedCauses(format, args))
	}
	return e
}

// Errorf returns an error whose localized template (resolved from code) accepts
// positional printf arguments. Any %w causes are preserved in the unwrap chain;
// when no Formatter is registered yet, non-nil error arguments are preserved as
// wrapped causes so errors.Is and errors.As continue to work in headless mode.
func Errorf(code Code, args ...any) error {
	e := &Error{
		Code:       code,
		FormatArgs: slices.Clone(args),
	}
	if hasErrorArg(args) {
		var causes []error
		if fn := currentFormatter(); fn != nil && code != "" {
			if tmpl := fn(code, nil); countPrintfVerbs(tmpl) > 0 {
				causes = extractWrappedCauses(tmpl, args)
			} else {
				causes = collectErrorArgs(args)
			}
		} else {
			causes = collectErrorArgs(args)
		}
		assignCauses(e, causes)
	}
	return e
}

// Error formats the structured error in the active locale when a Formatter is
// registered, or produces a deterministic fallback string otherwise.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	base := renderBase(e.Code, e.Args, e.Fallback)

	if e.detailFormat != "" {
		detailErr := fmt.Errorf(e.detailFormat, e.detailArgs...)
		if base == "" {
			return detailErr.Error()
		}
		if hasSingleErrorVerb(base) {
			return fmt.Errorf(base, detailErr).Error()
		}
		return joinPrefixDetail(base, detailErr.Error())
	}

	if len(e.FormatArgs) > 0 {
		if base == "" {
			return formatArgsOnly(e.FormatArgs)
		}
		if countPrintfVerbs(base) > 0 {
			return fmt.Errorf(base, e.FormatArgs...).Error()
		}
		return formatFallbackWithArgs(base, e.FormatArgs)
	}

	causes := e.causes()
	if len(causes) == 0 {
		return base
	}
	if len(causes) == 1 {
		if base == "" {
			return causes[0].Error()
		}
		if hasSingleErrorVerb(base) {
			return fmt.Errorf(base, causes[0]).Error()
		}
		return joinPrefixDetail(base, causes[0].Error())
	}

	parts := make([]string, 0, len(causes))
	for _, cause := range causes {
		if msg := cause.Error(); msg != "" {
			parts = append(parts, msg)
		}
	}
	joined := strings.Join(parts, "; ")
	if base == "" {
		return joined
	}
	if joined == "" {
		return base
	}
	if hasSingleErrorVerb(base) {
		return fmt.Errorf(base, stringError(joined)).Error()
	}
	return joinPrefixDetail(base, joined)
}

// Unwrap returns the wrapped cause. When multiple causes are present, Unwrap
// returns an error implementing Unwrap() []error so errors.Is and errors.As
// inspect every cause.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	if len(e.Extra) == 0 {
		return e.Err
	}
	causes := e.causes()
	switch len(causes) {
	case 0:
		return nil
	case 1:
		return causes[0]
	default:
		return multiCause(causes)
	}
}

func (e *Error) causes() []error {
	if len(e.Extra) == 0 {
		if e.Err == nil {
			return nil
		}
		return []error{e.Err}
	}
	out := make([]error, 0, 1+len(e.Extra))
	if e.Err != nil {
		out = append(out, e.Err)
	}
	for _, extra := range e.Extra {
		if extra != nil {
			out = append(out, extra)
		}
	}
	return out
}

// CodeOf returns the outermost non-empty Code found in err's error chain.
func CodeOf(err error) (Code, bool) {
	if err == nil {
		return "", false
	}
	if ce, ok := err.(*Error); ok && ce != nil && ce.Code != "" {
		return ce.Code, true
	}
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		return CodeOf(u.Unwrap())
	case interface{ Unwrap() []error }:
		for _, child := range u.Unwrap() {
			if code, ok := CodeOf(child); ok {
				return code, true
			}
		}
	}
	return "", false
}

// IsCode reports whether any *Error in err's unwrap chain carries code.
func IsCode(err error, code Code) bool {
	if err == nil || code == "" {
		return false
	}
	if ce, ok := err.(*Error); ok && ce != nil && ce.Code == code {
		return true
	}
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		return IsCode(u.Unwrap(), code)
	case interface{ Unwrap() []error }:
		for _, child := range u.Unwrap() {
			if IsCode(child, code) {
				return true
			}
		}
	}
	return false
}

// Text is a structured, closure-free localizable text value suitable for
// domain structs, snapshots, and JSON/FFI boundaries. The zero value represents
// empty text.
type Text struct {
	Code  Code           `json:"code,omitempty"`
	Args  map[string]any `json:"args,omitempty"`
	Raw   string         `json:"raw,omitempty"`
	Parts []Text         `json:"parts,omitempty"`
	Sep   string         `json:"sep,omitempty"`
	Cause string         `json:"cause,omitempty"`
	Err   error          `json:"-"`
}

// Key returns a Text referencing a static Code.
func Key(code Code) Text {
	if code == "" {
		return Text{}
	}
	return Text{Code: code}
}

// NamedText returns a Text referencing a parameterized Code with alternating
// placeholder name and value pairs.
func NamedText(code Code, kv ...any) Text {
	if code == "" {
		return Text{}
	}
	return Text{
		Code: code,
		Args: parseNamedArgs(kv),
	}
}

// RawText returns a literal, non-localized Text value.
func RawText(s string) Text {
	return Text{Raw: s}
}

// FromError builds a Text representing err without eagerly formatting it.
func FromError(err error) Text {
	if err == nil {
		return Text{}
	}
	if ce, ok := err.(*Error); ok {
		if ce == nil {
			return Text{}
		}
		return Text{
			Code: ce.Code,
			Args: cloneArgs(ce.Args),
			Err:  err,
		}
	}
	return Text{Err: err}
}

// Concat joins parts with sep when rendered, skipping empty rendered parts.
func Concat(sep string, parts ...Text) Text {
	if len(parts) == 0 {
		return Text{}
	}
	return Text{
		Parts: slices.Clone(parts),
		Sep:   sep,
	}
}

// Empty reports whether rendering t produces an empty string.
func (t Text) Empty() bool {
	if t.Code == "" && t.Raw == "" && t.Cause == "" && t.Err == nil && len(t.Parts) == 0 {
		return true
	}
	return t.String() == ""
}

// String renders t in the active locale when a Formatter is registered, or
// returns a deterministic fallback string otherwise.
func (t Text) String() string {
	if t.Err != nil {
		return t.Err.Error()
	}
	if len(t.Parts) > 0 {
		rendered := make([]string, 0, len(t.Parts))
		for _, part := range t.Parts {
			if s := part.String(); s != "" {
				rendered = append(rendered, s)
			}
		}
		return strings.Join(rendered, t.Sep)
	}
	if t.Code != "" {
		base := renderBase(t.Code, t.Args, t.Raw)
		if t.Cause != "" {
			if hasSingleErrorVerb(base) {
				return fmt.Errorf(base, stringError(t.Cause)).Error()
			}
			return joinPrefixDetail(base, t.Cause)
		}
		return base
	}
	if t.Raw != "" {
		if t.Cause != "" {
			return joinPrefixDetail(t.Raw, t.Cause)
		}
		return t.Raw
	}
	return t.Cause
}

// MarshalJSON preserves structured Code/Args/Cause fields when possible and
// materializes non-JSON-serializable Err values so round-tripping never loses
// error text.
func (t Text) MarshalJSON() ([]byte, error) {
	type textJSON struct {
		Code  Code           `json:"code,omitempty"`
		Args  map[string]any `json:"args,omitempty"`
		Raw   string         `json:"raw,omitempty"`
		Parts []Text         `json:"parts,omitempty"`
		Sep   string         `json:"sep,omitempty"`
		Cause string         `json:"cause,omitempty"`
	}
	out := textJSON{
		Code:  t.Code,
		Args:  t.Args,
		Raw:   t.Raw,
		Parts: t.Parts,
		Sep:   t.Sep,
		Cause: t.Cause,
	}
	if t.Err != nil && out.Raw == "" && out.Cause == "" {
		if ce, ok := t.Err.(*Error); ok && ce != nil && ce.Code != "" &&
			ce.detailFormat == "" && len(ce.FormatArgs) == 0 && len(ce.Extra) == 0 {
			out.Code = ce.Code
			out.Args = ce.Args
			out.Raw = ce.Fallback
			if ce.Err != nil {
				out.Cause = ce.Err.Error()
			}
		} else {
			out.Code = ""
			out.Args = nil
			out.Raw = t.Err.Error()
		}
	}
	return json.Marshal(out)
}

type multiCause []error

func (m multiCause) Error() string {
	parts := make([]string, 0, len(m))
	for _, err := range m {
		if err != nil {
			if msg := err.Error(); msg != "" {
				parts = append(parts, msg)
			}
		}
	}
	return strings.Join(parts, "; ")
}

func (m multiCause) Unwrap() []error { return []error(m) }

type stringError string

func (s stringError) Error() string { return string(s) }

type probeError int

func (probeError) Error() string { return "" }

func assignCauses(e *Error, causes []error) {
	if len(causes) == 0 {
		return
	}
	e.Err = causes[0]
	if len(causes) > 1 {
		e.Extra = causes[1:]
	}
}

func hasErrorArg(args []any) bool {
	for _, arg := range args {
		if _, ok := arg.(error); ok {
			return true
		}
	}
	return false
}

func collectErrorArgs(args []any) []error {
	var causes []error
	for _, arg := range args {
		if err, ok := arg.(error); ok && err != nil {
			causes = append(causes, err)
		}
	}
	return causes
}

// extractWrappedCauses uses placeholder errors with fmt.Errorf so Go's exact
// %w verb parsing determines wrapped causes without formatting args upfront.
func extractWrappedCauses(format string, args []any) []error {
	if !hasErrorArg(args) {
		return nil
	}
	probeArgs := make([]any, len(args))
	for i, arg := range args {
		if _, ok := arg.(error); ok {
			probeArgs[i] = probeError(i)
		}
	}
	probed := fmt.Errorf(format, probeArgs...)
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

func parseNamedArgs(kv []any) map[string]any {
	if len(kv) < 2 {
		return nil
	}
	var args map[string]any
	for i := 0; i+1 < len(kv); i += 2 {
		name, ok := kv[i].(string)
		if !ok || name == "" {
			continue
		}
		if args == nil {
			args = make(map[string]any, len(kv)/2)
		}
		args[name] = kv[i+1]
	}
	return args
}

func cloneArgs(args map[string]any) map[string]any {
	if len(args) == 0 {
		return nil
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = v
	}
	return out
}

func renderBase(code Code, args map[string]any, fallback string) string {
	if fn := currentFormatter(); fn != nil && code != "" {
		if formatted := fn(code, args); formatted != "" {
			return formatted
		}
	}
	if fallback != "" {
		return fallback
	}
	return formatFallbackCode(code, args)
}

func formatFallbackCode(code Code, args map[string]any) string {
	if code == "" {
		return ""
	}
	if len(args) == 0 {
		return string(code)
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	b.WriteString(string(code))
	b.WriteString(" (")
	for i, k := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(k)
		b.WriteByte('=')
		fmt.Fprint(&b, args[k])
	}
	b.WriteByte(')')
	return b.String()
}

func formatArgsOnly(args []any) string {
	parts := make([]string, 0, len(args))
	for _, arg := range args {
		parts = append(parts, fmt.Sprint(arg))
	}
	return strings.Join(parts, ": ")
}

func formatFallbackWithArgs(base string, args []any) string {
	detail := formatArgsOnly(args)
	if detail == "" {
		return base
	}
	return joinPrefixDetail(base, detail)
}

func joinPrefixDetail(prefix, detail string) string {
	if prefix == "" {
		return detail
	}
	if detail == "" {
		return prefix
	}
	// Avoid doubling a trailing ASCII or fullwidth (U+FF1A) colon from a localized prefix.
	if strings.HasSuffix(prefix, ": ") || strings.HasSuffix(prefix, "\uff1a") {
		return prefix + detail
	}
	return prefix + ": " + detail
}

func countPrintfVerbs(format string) int {
	count, _ := scanPrintfVerbs(format)
	return count
}

func hasSingleErrorVerb(format string) bool {
	count, verb := scanPrintfVerbs(format)
	return count == 1 && (verb == 'w' || verb == 'v' || verb == 's' || verb == 'q')
}

// scanPrintfVerbs counts Go fmt verbs in format and returns the verb rune when
// exactly one verb is present. Escaped "%%" sequences are ignored.
func scanPrintfVerbs(format string) (count int, single rune) {
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			continue
		}
		i++
		if i >= len(format) {
			break
		}
		if format[i] == '%' {
			continue
		}
		i = skipArgIndex(format, i)
		for i < len(format) && strings.IndexByte("+-#0", format[i]) >= 0 {
			i++
		}
		if i < len(format) && format[i] == '*' {
			i++
		} else {
			next := skipArgIndex(format, i)
			if next != i && next < len(format) && format[next] == '*' {
				i = next + 1
			} else {
				for i < len(format) && format[i] >= '0' && format[i] <= '9' {
					i++
				}
			}
		}
		if i < len(format) && format[i] == '.' {
			i++
			if i < len(format) && format[i] == '*' {
				i++
			} else {
				next := skipArgIndex(format, i)
				if next != i && next < len(format) && format[next] == '*' {
					i = next + 1
				} else {
					for i < len(format) && format[i] >= '0' && format[i] <= '9' {
						i++
					}
				}
			}
		}
		i = skipArgIndex(format, i)
		if i < len(format) && isASCIIAlpha(format[i]) {
			count++
			if count == 1 {
				single = rune(format[i])
			} else {
				single = 0
			}
		}
	}
	return count, single
}

func skipArgIndex(s string, i int) int {
	if i >= len(s) || s[i] != '[' {
		return i
	}
	j := i + 1
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	if j > i+1 && j < len(s) && s[j] == ']' {
		return j + 1
	}
	return i
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
