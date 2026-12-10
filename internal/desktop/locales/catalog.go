package locales

import (
	"github.com/egoist/mygo/i18n"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

func init() {
	errcode.SetFormatter(func(code errcode.Code, args map[string]any) string {
		return Catalog.Format(i18n.Locale(), string(code), args)
	})
}

// Locale returns the active application locale tag.
func Locale() string { return i18n.Locale() }

// T returns the localized message for key in the active app language.
func T(key string) string { return Catalog.Format(i18n.Locale(), key, nil) }

// Fn returns a deferred lookup function for key.
func Fn(key string) func() string { return func() string { return T(key) } }

// Key returns a deferred Text bound to key.
func Key(key string) Text { return Deferred(Fn(key)) }

// Named formats an ICU message with alternating parameter name, value pairs.
func Named(key string, kv ...any) string {
	args := make(map[string]any, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		name, ok := kv[i].(string)
		if !ok {
			continue
		}
		args[name] = kv[i+1]
	}
	return Catalog.Format(i18n.Locale(), key, args)
}

// Err returns a localized error backed by key.
func Err(key string) error { return NewError(Fn(key)) }

// Errf formats a localized error backed by key while preserving %w wrapping.
func Errf(key string, args ...any) error { return Errorf(Fn(key), args...) }
