package errcode

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
)

type countingError struct {
	text  string
	calls int
}

func (e *countingError) Error() string {
	e.calls++
	return e.text
}

type customTypedError struct {
	id int
}

func (e *customTypedError) Error() string {
	return fmt.Sprintf("custom#%d", e.id)
}

func withFormatter(t *testing.T, fn Formatter) {
	t.Helper()
	prev := currentFormatter()
	SetFormatter(fn)
	t.Cleanup(func() {
		SetFormatter(prev)
	})
}

func TestNewAndSentinels(t *testing.T) {
	withFormatter(t, nil)

	sentinel := New("vaultLocked")
	if got := sentinel.Error(); got != "vaultLocked" {
		t.Fatalf("headless New().Error() = %q, want %q", got, "vaultLocked")
	}
	if !errors.Is(sentinel, sentinel) {
		t.Fatal("errors.Is failed for sentinel identity")
	}
	if !IsCode(sentinel, "vaultLocked") {
		t.Fatal("IsCode failed for sentinel")
	}
	if code, ok := CodeOf(sentinel); !ok || code != "vaultLocked" {
		t.Fatalf("CodeOf(sentinel) = (%q, %v), want (%q, true)", code, ok, "vaultLocked")
	}

	locale := "zh-Hans"
	SetFormatter(func(code Code, _ map[string]any) string {
		if code == "vaultLocked" {
			if locale == "en" {
				return "The credential vault is locked"
			}
			return "凭据库已锁定"
		}
		return string(code)
	})

	if got := sentinel.Error(); got != "凭据库已锁定" {
		t.Fatalf("zh-Hans New().Error() = %q", got)
	}
	locale = "en"
	if got := sentinel.Error(); got != "The credential vault is locked" {
		t.Fatalf("en New().Error() = %q", got)
	}
}

func TestNamedFormattingAndEdgeCases(t *testing.T) {
	withFormatter(t, nil)

	err := Named("policySummary", "via", "sudo", "count", 3)
	// Keys must be sorted deterministically in headless fallback.
	if got, want := err.Error(), "policySummary (count=3, via=sudo)"; got != want {
		t.Fatalf("headless Named().Error() = %q, want %q", got, want)
	}

	// Non-string keys, empty keys, and dangling trailing key are safely ignored.
	safe := Named("policySummary", 123, "skip", "", "empty", "via", "ssh", nil, "nilkey", "dangling")
	if got, want := safe.Error(), "policySummary (via=ssh)"; got != want {
		t.Fatalf("Named with invalid keys = %q, want %q", got, want)
	}

	emptyKV := Named("policySummary", 42, "only-invalid")
	if got, want := emptyKV.Error(), "policySummary"; got != want {
		t.Fatalf("Named with only invalid keys = %q, want %q", got, want)
	}

	SetFormatter(func(code Code, args map[string]any) string {
		return fmt.Sprintf("code=%s via=%v count=%v", code, args["via"], args["count"])
	})
	if got, want := err.Error(), "code=policySummary via=sudo count=3"; got != want {
		t.Fatalf("formatted Named().Error() = %q, want %q", got, want)
	}
}

func TestWrapAndTemplates(t *testing.T) {
	withFormatter(t, nil)

	// Wrap(code, nil) behaves cleanly like New(code).
	nilWrapped := Wrap("noCause", nil)
	if got := nilWrapped.Error(); got != "noCause" {
		t.Fatalf("Wrap(code, nil).Error() = %q, want %q", got, "noCause")
	}
	if errors.Unwrap(nilWrapped) != nil {
		t.Fatalf("errors.Unwrap(Wrap(code, nil)) = %v, want nil", errors.Unwrap(nilWrapped))
	}

	cause := &customTypedError{id: 9}
	err := Wrap("wgSetup", cause)
	if got := err.Error(); got != "wgSetup: custom#9" {
		t.Fatalf("headless Wrap().Error() = %q, want %q", got, "wgSetup: custom#9")
	}
	if errors.Unwrap(err) != cause {
		t.Fatalf("errors.Unwrap(err) = %v, want %v", errors.Unwrap(err), cause)
	}
	if !errors.Is(err, cause) {
		t.Fatal("errors.Is failed on Wrap")
	}
	var target *customTypedError
	if !errors.As(err, &target) || target.id != 9 {
		t.Fatalf("errors.As failed on Wrap: target=%v", target)
	}

	// Formatter templates: %w verb, plain prefix, trailing ": ", trailing "：".
	templates := map[Code]string{
		"wgSetup":      "Unable to create the WireGuard tunnel: %w",
		"wgSetupZh":    "无法建立 WireGuard 隧道：%w",
		"plainPrefix":  "Operation failed",
		"colonPrefix":  "Unable to read Windows information: ",
		"zhColon":      "读取 Windows 基础信息失败：",
		"percentProse": "50% done",
	}
	SetFormatter(func(code Code, _ map[string]any) string {
		if s, ok := templates[code]; ok {
			return s
		}
		return string(code)
	})

	cases := []struct {
		code Code
		want string
	}{
		{"wgSetup", "Unable to create the WireGuard tunnel: custom#9"},
		{"wgSetupZh", "无法建立 WireGuard 隧道：custom#9"},
		{"plainPrefix", "Operation failed: custom#9"},
		{"colonPrefix", "Unable to read Windows information: custom#9"},
		{"zhColon", "读取 Windows 基础信息失败：custom#9"},
		{"percentProse", "50% done: custom#9"},
	}
	for _, tc := range cases {
		if got := Wrap(tc.code, cause).Error(); got != tc.want {
			t.Errorf("Wrap(%q, cause).Error() = %q, want %q", tc.code, got, tc.want)
		}
	}
}

func TestWrapfSemantics(t *testing.T) {
	withFormatter(t, nil)

	// Non-wrapping %v does not call Error() upfront and does not unwrap.
	ce := &countingError{text: "boom"}
	nonWrap := Wrapf("opFailed", "detail: %v", ce)
	if ce.calls != 0 {
		t.Fatalf("countingError.Error() called %d times at Wrapf creation, want 0", ce.calls)
	}
	if errors.Unwrap(nonWrap) != nil || errors.Is(nonWrap, ce) {
		t.Fatal("Wrapf with percent-v unexpectedly unwrapped error")
	}
	if got, want := nonWrap.Error(), "opFailed: detail: boom"; got != want {
		t.Fatalf("Wrapf %%v Error() = %q, want %q", got, want)
	}
	if ce.calls != 1 {
		t.Fatalf("countingError.Error() called %d times after single Error(), want 1", ce.calls)
	}

	// Single %w preserves exact unwrap identity and dynamic inner locale switching.
	locale := "zh-Hans"
	SetFormatter(func(code Code, _ map[string]any) string {
		switch code {
		case "outerCode":
			if locale == "en" {
				return "Outer failed"
			}
			return "外层失败"
		case "innerCode":
			if locale == "en" {
				return "inner detail"
			}
			return "内层详情"
		default:
			return string(code)
		}
	})

	inner := New("innerCode")
	wrapped := Wrapf("outerCode", "%s: %w", "/tmp/a", inner)
	if errors.Unwrap(wrapped) != inner {
		t.Fatalf("errors.Unwrap(wrapped) = %v, want %v", errors.Unwrap(wrapped), inner)
	}
	if !errors.Is(wrapped, inner) {
		t.Fatal("errors.Is failed on single %w Wrapf")
	}
	if got, want := wrapped.Error(), "外层失败: /tmp/a: 内层详情"; got != want {
		t.Fatalf("zh Wrapf Error() = %q, want %q", got, want)
	}
	locale = "en"
	if got, want := wrapped.Error(), "Outer failed: /tmp/a: inner detail"; got != want {
		t.Fatalf("en Wrapf Error() = %q, want %q", got, want)
	}

	// Multiple %w preserves both causes for errors.Is and errors.As.
	errA := errors.New("alpha")
	errB := &customTypedError{id: 7}
	multi := Wrapf("outerCode", "both %w and %w", errA, errB)
	if !errors.Is(multi, errA) {
		t.Fatal("errors.Is missing first wrapped error in multi %w Wrapf")
	}
	var target *customTypedError
	if !errors.As(multi, &target) || target.id != 7 {
		t.Fatalf("errors.As missing second wrapped error in multi %%w Wrapf: %v", target)
	}
	if got, want := multi.Error(), "Outer failed: both alpha and custom#7"; got != want {
		t.Fatalf("multi Wrapf Error() = %q, want %q", got, want)
	}

	// Empty format falls back to formatted code cleanly.
	emptyFmt := Wrapf("outerCode", "")
	if got, want := emptyFmt.Error(), "Outer failed"; got != want {
		t.Fatalf("Wrapf with empty format = %q, want %q", got, want)
	}
}

func TestErrorfCatalogTemplatesAndHeadless(t *testing.T) {
	withFormatter(t, nil)

	// Headless mode: preserves error cause and produces clean deterministic fallback.
	cause := &customTypedError{id: 42}
	headless := Errorf("commitUncertain", "/dst/file", cause)
	if !errors.Is(headless, cause) {
		t.Fatal("headless Errorf did not preserve cause for errors.Is")
	}
	if errors.Unwrap(headless) != cause {
		t.Fatalf("headless Errorf Unwrap = %v, want %v", errors.Unwrap(headless), cause)
	}
	if got, want := headless.Error(), "commitUncertain: /dst/file: custom#42"; got != want {
		t.Fatalf("headless Errorf Error() = %q, want %q", got, want)
	}

	// With formatter registered: substitutes catalog template verbs dynamically.
	locale := "zh-Hans"
	SetFormatter(func(code Code, _ map[string]any) string {
		switch code {
		case "wgConfigLine":
			if locale == "en" {
				return "Invalid WireGuard configuration at line %d."
			}
			return "WireGuard 配置第 %d 行无效。"
		case "commitUncertain":
			if locale == "en" {
				return "Commit uncertain: %s: %w"
			}
			return "提交不确定：%s：%w"
		case "nonWrapVerb":
			return "Could not listen. %v"
		default:
			return string(code)
		}
	})

	lineErr := Errorf("wgConfigLine", 12)
	if got, want := lineErr.Error(), "WireGuard 配置第 12 行无效。"; got != want {
		t.Fatalf("zh Errorf(wgConfigLine) = %q, want %q", got, want)
	}
	locale = "en"
	if got, want := lineErr.Error(), "Invalid WireGuard configuration at line 12."; got != want {
		t.Fatalf("en Errorf(wgConfigLine) = %q, want %q", got, want)
	}
	if got, want := headless.Error(), "Commit uncertain: /dst/file: custom#42"; got != want {
		t.Fatalf("formatted Errorf(commitUncertain) = %q, want %q", got, want)
	}

	// With formatter active and %v verb, Errorf does not unwrap and does not format eagerly.
	ce := &countingError{text: "addr in use"}
	nonWrap := Errorf("nonWrapVerb", ce)
	if ce.calls != 0 {
		t.Fatalf("Errorf eagerly formatted countingError %d times", ce.calls)
	}
	if errors.Unwrap(nonWrap) != nil || errors.Is(nonWrap, ce) {
		t.Fatal("Errorf with percent-v catalog template unexpectedly unwrapped cause")
	}
	if got, want := nonWrap.Error(), "Could not listen. addr in use"; got != want {
		t.Fatalf("Errorf(nonWrapVerb) = %q, want %q", got, want)
	}

	// Unknown key (formatter returns code itself with no verbs): no %!(EXTRA ...) artifact.
	unknown := Errorf("unregisteredCode", "arg1", 99)
	if got, want := unknown.Error(), "unregisteredCode: arg1: 99"; got != want {
		t.Fatalf("unknown Errorf = %q, want %q", got, want)
	}
}

func TestCodeOfAndIsCode(t *testing.T) {
	if code, ok := CodeOf(nil); ok || code != "" {
		t.Fatalf("CodeOf(nil) = (%q, %v), want (\"\", false)", code, ok)
	}
	if IsCode(nil, "foo") {
		t.Fatal("IsCode(nil, foo) = true, want false")
	}

	var typedNil *Error
	if code, ok := CodeOf(typedNil); ok || code != "" {
		t.Fatalf("CodeOf(typedNil) = (%q, %v), want (\"\", false)", code, ok)
	}
	if IsCode(typedNil, "foo") {
		t.Fatal("IsCode(typedNil, foo) = true, want false")
	}
	if typedNil.Error() != "" || typedNil.Unwrap() != nil {
		t.Fatal("typed nil *Error methods must return zero values")
	}

	inner := New("innerCode")
	outer := Wrap("outerCode", inner)
	stdWrapped := fmt.Errorf("context: %w", outer)

	if code, ok := CodeOf(stdWrapped); !ok || code != "outerCode" {
		t.Fatalf("CodeOf(stdWrapped) = (%q, %v), want (outerCode, true)", code, ok)
	}
	if !IsCode(stdWrapped, "outerCode") {
		t.Fatal("IsCode missed outerCode")
	}
	if !IsCode(stdWrapped, "innerCode") {
		t.Fatal("IsCode missed innerCode")
	}
	if IsCode(stdWrapped, "missing") || IsCode(stdWrapped, "") {
		t.Fatal("IsCode matched unexpected code")
	}

	joined := errors.Join(errors.New("plain"), New("joinedA"), New("joinedB"))
	if code, ok := CodeOf(joined); !ok || code != "joinedA" {
		t.Fatalf("CodeOf(joined) = (%q, %v), want (joinedA, true)", code, ok)
	}
	if !IsCode(joined, "joinedA") || !IsCode(joined, "joinedB") {
		t.Fatal("IsCode missed joined error codes")
	}
}

func TestErrorStructFallbackAndExtra(t *testing.T) {
	withFormatter(t, nil)

	zero := &Error{}
	if zero.Error() != "" || zero.Unwrap() != nil {
		t.Fatalf("zero Error = (%q, %v), want empty", zero.Error(), zero.Unwrap())
	}

	withFallback := &Error{
		Code:     "customCode",
		Fallback: "Custom English fallback",
		Err:      errors.New("cause-1"),
		Extra:    []error{errors.New("cause-2")},
	}
	if got, want := withFallback.Error(), "Custom English fallback: cause-1; cause-2"; got != want {
		t.Fatalf("Error with Fallback+Extra = %q, want %q", got, want)
	}
	if !errors.Is(withFallback, withFallback.Err) || !errors.Is(withFallback, withFallback.Extra[0]) {
		t.Fatal("errors.Is failed for Error with Err and Extra")
	}

	// Formatter overrides Fallback when registered.
	SetFormatter(func(code Code, _ map[string]any) string {
		if code == "customCode" {
			return "Localized custom"
		}
		return ""
	})
	if got, want := withFallback.Error(), "Localized custom: cause-1; cause-2"; got != want {
		t.Fatalf("formatted Error with Extra = %q, want %q", got, want)
	}
}

func TestTextConstructorsConcatAndJSON(t *testing.T) {
	withFormatter(t, nil)

	// Zero / empty cases.
	for name, txt := range map[string]Text{
		"zero":           {},
		"emptyKey":       Key(""),
		"emptyNamed":     NamedText("", "k", "v"),
		"emptyRaw":       RawText(""),
		"nilError":       FromError(nil),
		"typedNilError":  FromError((*Error)(nil)),
		"emptyConcat":    Concat(", "),
		"allEmptyConcat": Concat(", ", Text{}, RawText(""), FromError(nil)),
	} {
		if !txt.Empty() || txt.String() != "" {
			t.Errorf("%s: Empty()=%v String()=%q, want true / empty", name, txt.Empty(), txt.String())
		}
	}

	// FromError must be lazy (no premature Error() call).
	ce := &countingError{text: "disk full"}
	fromCE := FromError(ce)
	if ce.calls != 0 {
		t.Fatalf("FromError called Error() %d times upfront, want 0", ce.calls)
	}
	if got := fromCE.String(); got != "disk full" {
		t.Fatalf("FromError(ce).String() = %q, want %q", got, "disk full")
	}
	if ce.calls != 1 {
		t.Fatalf("FromError(ce) called Error() %d times, want 1", ce.calls)
	}

	// Concat skips empty parts and isolates caller's slice.
	parts := []Text{Key("first"), Text{}, RawText("middle"), RawText(""), NamedText("last", "via", "sudo")}
	joined := Concat("; ", parts...)
	parts[0] = RawText("mutated")
	if got, want := joined.String(), "first; middle; last (via=sudo)"; got != want {
		t.Fatalf("headless Concat.String() = %q, want %q", got, want)
	}

	// Formatter dynamically updates Text.
	locale := "zh-Hans"
	SetFormatter(func(code Code, args map[string]any) string {
		switch code {
		case "first":
			if locale == "en" {
				return "First"
			}
			return "第一"
		case "last":
			if locale == "en" {
				return fmt.Sprintf("via %v", args["via"])
			}
			return fmt.Sprintf("经由 %v", args["via"])
		case "wgSetup":
			if locale == "en" {
				return "WireGuard failed: %w"
			}
			return "WireGuard 失败：%w"
		default:
			return string(code)
		}
	})

	if got, want := joined.String(), "第一; middle; 经由 sudo"; got != want {
		t.Fatalf("zh Concat.String() = %q, want %q", got, want)
	}
	locale = "en"
	if got, want := joined.String(), "First; middle; via sudo"; got != want {
		t.Fatalf("en Concat.String() = %q, want %q", got, want)
	}

	// JSON round-trip preserves structured keys and materialized error text.
	roundTripCases := []struct {
		name string
		in   Text
		want string
	}{
		{"key", Key("first"), "First"},
		{"named", NamedText("last", "via", "sudo"), "via sudo"},
		{"raw", RawText("literal"), "literal"},
		{"concat", Concat(" | ", Key("first"), RawText("x"), FromError(errors.New("boom"))), "First | x | boom"},
		{"wrappedErr", FromError(Wrap("wgSetup", errors.New("refused"))), "WireGuard failed: refused"},
		{"plainErr", FromError(errors.New("io timeout")), "io timeout"},
	}
	for _, tc := range roundTripCases {
		data, err := json.Marshal(tc.in)
		if err != nil {
			t.Fatalf("%s: json.Marshal failed: %v", tc.name, err)
		}
		var decoded Text
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("%s: json.Unmarshal(%s) failed: %v", tc.name, data, err)
		}
		if got := decoded.String(); got != tc.want {
			t.Errorf("%s: round-trip String() = %q, want %q (json=%s)", tc.name, got, tc.want, data)
		}
	}
}

func TestSetFormatterConcurrency(t *testing.T) {
	withFormatter(t, nil)

	err := Wrap("raceCode", errors.New("cause"))
	txt := Concat(": ", Key("raceCode"), NamedText("raceNamed", "n", 1))

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 200 {
				if (id+i)%3 == 0 {
					SetFormatter(nil)
				} else {
					prefix := fmt.Sprintf("fmt-%d", id)
					SetFormatter(func(code Code, _ map[string]any) string {
						return prefix + ":" + string(code)
					})
				}
				if err.Error() == "" {
					t.Errorf("concurrent err.Error() returned empty")
				}
				if txt.String() == "" {
					t.Errorf("concurrent txt.String() returned empty")
				}
			}
		}(g)
	}
	wg.Wait()
}
