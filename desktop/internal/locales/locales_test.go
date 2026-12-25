package locales

import (
	"errors"
	"fmt"
	"testing"

	"github.com/egoist/mygo/i18n"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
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
	code int
}

func (e *customTypedError) Error() string {
	return fmt.Sprintf("code %d", e.code)
}

func TestErrorTextNil(t *testing.T) {
	txt := ErrorText(nil)
	if !txt.Empty() {
		t.Fatalf("ErrorText(nil).Empty() = false, want true")
	}
	if got := txt.String(); got != "" {
		t.Fatalf("ErrorText(nil).String() = %q, want empty", got)
	}
}

func TestErrorfNoWrapDoesNotReturnStaleDuplicateFromUnwrap(t *testing.T) {
	formatCalls := 0
	tmpl := "中文提示 %s"
	err := Errorf(func() string {
		formatCalls++
		return tmpl
	}, "item")

	if formatCalls != 0 {
		t.Fatalf("Errorf formatted %d times at creation without error args, want 0", formatCalls)
	}
	if got := errors.Unwrap(err); got != nil {
		t.Fatalf("errors.Unwrap(err) = %v, want nil when format has no %%w", got)
	}
	if got := err.Error(); got != "中文提示 item" {
		t.Fatalf("err.Error() = %q, want %q", got, "中文提示 item")
	}
	if formatCalls != 1 {
		t.Fatalf("formatCalls after first Error() = %d, want 1", formatCalls)
	}
	tmpl = "English message %s"
	if got := err.Error(); got != "English message item" {
		t.Fatalf("err.Error() after locale switch = %q, want %q", got, "English message item")
	}
}

func TestErrorfNoWrapWithErrorArgDoesNotUnwrap(t *testing.T) {
	sentinel := errors.New("boom")
	ce := &countingError{text: "boom"}
	err := Errorf(func() string { return "failed: %v" }, ce)
	if ce.calls != 0 {
		t.Fatalf("countingError.Error() called %d times at creation, want 0", ce.calls)
	}
	if got := errors.Unwrap(err); got != nil {
		t.Fatalf("errors.Unwrap(err) = %v, want nil when %%v is used instead of %%w", got)
	}
	if errors.Is(err, sentinel) || errors.Is(err, ce) {
		t.Fatal("errors.Is matched when format used percent-v instead of percent-w")
	}
	if got := err.Error(); got != "failed: boom" {
		t.Fatalf("err.Error() = %q, want %q", got, "failed: boom")
	}
	if ce.calls != 1 {
		t.Fatalf("countingError.Error() called %d times after single Error(), want 1", ce.calls)
	}
}

func TestErrorfWrapRetainsCauseAndFollowsLocale(t *testing.T) {
	typed := &customTypedError{code: 42}
	ce := &countingError{text: "inner"}
	wrapped := fmt.Errorf("%w: %w", typed, ce)

	before := ce.calls
	tmpl := "操作失败：%w"
	err := Errorf(func() string { return tmpl }, wrapped)
	if ce.calls != before {
		t.Fatalf("wrapped error formatted %d times at Errorf creation, want 0", ce.calls-before)
	}
	if got := errors.Unwrap(err); got != wrapped {
		t.Fatalf("errors.Unwrap(err) = %v, want original wrapped error %v", got, wrapped)
	}
	if !errors.Is(err, ce) {
		t.Fatal("errors.Is did not find wrapped cause")
	}
	var target *customTypedError
	if !errors.As(err, &target) || target.code != 42 {
		t.Fatalf("errors.As failed: target=%v", target)
	}
	if got := err.Error(); got != "操作失败：code 42: inner" {
		t.Fatalf("err.Error() = %q, want %q", got, "操作失败：code 42: inner")
	}
	if ce.calls != before {
		t.Fatalf("wrapped error formatted %d extra times on err.Error() (fmt.Errorf already cached its string in wrapped), got %d", ce.calls-before, ce.calls)
	}
	tmpl = "Operation failed: %w"
	if got := err.Error(); got != "Operation failed: code 42: inner" {
		t.Fatalf("err.Error() after locale switch = %q", got)
	}
}

func TestErrorfMultipleWraps(t *testing.T) {
	errA := errors.New("alpha")
	errB := &customTypedError{code: 7}
	err := Errorf(func() string { return "both %w and %w" }, errA, errB)

	if !errors.Is(err, errA) {
		t.Fatal("errors.Is missing first wrapped error")
	}
	var target *customTypedError
	if !errors.As(err, &target) || target.code != 7 {
		t.Fatal("errors.As missing second wrapped error")
	}
	if got := err.Error(); got != "both alpha and code 7" {
		t.Fatalf("err.Error() = %q", got)
	}
}

func TestCatalogLookupHelpers(t *testing.T) {
	if got := T("forwardTitle"); got == "" || got == "forwardTitle" {
		t.Fatalf("T(forwardTitle) = %q", got)
	}
	if got := Key("forwardTitle").String(); got != T("forwardTitle") {
		t.Fatalf("Key(forwardTitle) = %q, want %q", got, T("forwardTitle"))
	}
	if got := Named("mcpAuthorizedConnections", "granted", 2, "total", 5); got == "" || got == "mcpAuthorizedConnections" {
		t.Fatalf("Named(mcpAuthorizedConnections) = %q", got)
	}
	cause := errors.New("boom")
	if err := Errf("migrationTransferHistoryInvalid", cause); !errors.Is(err, cause) {
		t.Fatalf("Errf did not wrap cause: %v", err)
	}
	if err := Err("forwardTitle"); err.Error() != T("forwardTitle") {
		t.Fatalf("Err(forwardTitle) = %q, want %q", err.Error(), T("forwardTitle"))
	}
}

func TestNamedIgnoresNonStringKeysWithoutPanicking(t *testing.T) {
	want := Named("mcpAuthorizedConnections", "granted", 2, "total", 5)
	got := Named("mcpAuthorizedConnections", 123, "ignored", "granted", 2, nil, "also-ignored", "total", 5, "dangling")
	if got != want {
		t.Fatalf("Named with non-string keys = %q, want %q", got, want)
	}
	if out := Named("mcpAuthorizedConnections", 42, "bad"); out == "" {
		t.Fatal("Named with only non-string key returned empty string")
	}
}

func TestErrcodeFormatterIntegrationAndLocaleSwitch(t *testing.T) {
	active := "zh-Hans"
	i18n.SetLocaleFunc(func() string { return active })
	t.Cleanup(func() { i18n.SetLocaleFunc(nil) })

	cause := errors.New("boom")
	staticErr := errcode.New("forwardTitle")
	namedErr := errcode.Named("mcpPlainTextKeyName", "name", "sudo")
	wrapErr := errcode.Wrap("wgSetup", cause)
	fmtErr := errcode.Errorf("wgConfigLine", 7)
	wrapfErr := errcode.Wrapf("messageUnableToReadWindowsInformation", "%s: %w", "wmi", cause)

	errTxt := ErrorText(wrapErr)
	domTxt := errcode.Concat("", errcode.Key("messageUnableToCleanUpTemporaryFilesAfterCancellation"), errcode.FromError(staticErr))
	uiTxt := FromText(domTxt)

	if got, want := staticErr.Error(), T("forwardTitle"); got != want {
		t.Fatalf("zh staticErr = %q, want %q", got, want)
	}
	if got, want := namedErr.Error(), Named("mcpPlainTextKeyName", "name", "sudo"); got != want {
		t.Fatalf("zh namedErr = %q, want %q", got, want)
	}
	if got, want := wrapErr.Error(), Errf("wgSetup", cause).Error(); got != want {
		t.Fatalf("zh wrapErr = %q, want %q", got, want)
	}
	if got, want := fmtErr.Error(), Errf("wgConfigLine", 7).Error(); got != want {
		t.Fatalf("zh fmtErr = %q, want %q", got, want)
	}
	if got, want := wrapfErr.Error(), T("messageUnableToReadWindowsInformation")+"wmi: boom"; got != want {
		t.Fatalf("zh wrapfErr = %q, want %q", got, want)
	}
	if got, want := errTxt.String(), Errf("wgSetup", cause).Error(); got != want {
		t.Fatalf("zh ErrorText(wrapErr) = %q, want %q", got, want)
	}
	if got, want := uiTxt.String(), T("messageUnableToCleanUpTemporaryFilesAfterCancellation")+T("forwardTitle"); got != want {
		t.Fatalf("zh FromText(domTxt) = %q, want %q", got, want)
	}

	// Switch locale at runtime and verify all existing errors/texts re-render in English.
	active = "en"
	if got, want := staticErr.Error(), T("forwardTitle"); got != want {
		t.Fatalf("en staticErr = %q, want %q", got, want)
	}
	if got, want := namedErr.Error(), Named("mcpPlainTextKeyName", "name", "sudo"); got != want {
		t.Fatalf("en namedErr = %q, want %q", got, want)
	}
	if got, want := wrapErr.Error(), Errf("wgSetup", cause).Error(); got != want {
		t.Fatalf("en wrapErr = %q, want %q", got, want)
	}
	if got, want := fmtErr.Error(), Errf("wgConfigLine", 7).Error(); got != want {
		t.Fatalf("en fmtErr = %q, want %q", got, want)
	}
	if got, want := wrapfErr.Error(), T("messageUnableToReadWindowsInformation")+"wmi: boom"; got != want {
		t.Fatalf("en wrapfErr = %q, want %q", got, want)
	}
	if got, want := errTxt.String(), Errf("wgSetup", cause).Error(); got != want {
		t.Fatalf("en ErrorText(wrapErr) = %q, want %q", got, want)
	}
	if got, want := uiTxt.String(), T("messageUnableToCleanUpTemporaryFilesAfterCancellation")+T("forwardTitle"); got != want {
		t.Fatalf("en FromText(domTxt) = %q, want %q", got, want)
	}
	if !FromText(errcode.Text{}).Empty() {
		t.Fatal("FromText(empty).Empty() = false, want true")
	}
}
