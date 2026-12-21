package host

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

// ConfigureDataDirectory configures MyGo's user data, cache, and log paths and
// returns the resolved application data directory.
//
// Plain go run and MyGo's dev bundle share a development namespace. Release
// bundles use Burrow; tests use temporary stores and never call Run.
func ConfigureDataDirectory() (string, error) {
	name := "Burrow"
	if !mygo.App.IsPackaged() || strings.HasSuffix(mygo.App.Name(), " Dev") {
		name = "Burrow Dev"
	}
	mygo.App.SetName(name)
	var base string
	var err error
	if runtime.GOOS == "windows" {
		base = os.Getenv("LOCALAPPDATA")
		if base == "" {
			return "", errors.New("LOCALAPPDATA is unavailable")
		}
	} else if runtime.GOOS == "linux" {
		base = os.Getenv("XDG_DATA_HOME")
		if base == "" {
			base, err = os.UserHomeDir()
			base = filepath.Join(base, ".local", "share")
		}
	} else {
		base, err = os.UserConfigDir()
	}
	if err != nil {
		return "", err
	}
	directory := filepath.Join(base, name)
	mygo.App.SetPath(mygo.PathUserData, directory)
	if runtime.GOOS == "windows" {
		mygo.App.SetPath(mygo.PathCache, filepath.Join(directory, "cache"))
		mygo.App.SetPath(mygo.PathLogs, filepath.Join(directory, "logs"))
	}
	return directory, nil
}

type legacyCredentialStoreAdapter struct {
	module mygo.SecretsModule
}

func (s legacyCredentialStoreAdapter) Get(account string) ([]byte, error) {
	value, err := s.module.Get(account)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, app.ErrLegacySecretNotFound
	}
	return value, err
}

// LegacyCredentialStore returns the OS secret store holding pre-vault session
// passwords and key passphrases for the active Burrow namespace.
func LegacyCredentialStore() app.LegacyCredentialStore {
	service := "dev.burrow.app"
	if mygo.App.Name() == "Burrow Dev" {
		service += ".dev"
	}
	return legacyCredentialStoreAdapter{module: mygo.Secrets.Service(service)}
}

// IsPackaged reports whether the current process is running from a packaged
// desktop application bundle.
func IsPackaged() bool {
	return mygo.App.IsPackaged()
}

// AppName returns the active application display name configured on the host.
func AppName() string {
	return mygo.App.Name()
}

// NativeLibDir returns the directory containing bundled native shared libraries
// (Contents/Resources inside a macOS app bundle, or the executable directory).
func NativeLibDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	dir := filepath.Dir(exe)
	if runtime.GOOS == "darwin" && filepath.Base(dir) == "MacOS" {
		return filepath.Join(filepath.Dir(dir), "Resources")
	}
	return dir
}

// AppVersion returns the packaged application version, or "dev" when running
// without bundle version metadata.
func AppVersion() string {
	if version := mygo.App.Version(); version != "" {
		return version
	}
	return "dev"
}

// FormatLocale returns the BCP 47 locale tag combining the app's UI language
// with the OS region format preferences.
func FormatLocale() string {
	return mygo.App.Region().FormatLocale(mygo.App.Locale())
}

// Quit initiates the native application quit flow.
func Quit() {
	mygo.App.Quit()
}

// Relaunch restarts the application process through the host runtime.
func Relaunch() {
	mygo.App.Relaunch()
}

// WriteClipboardText copies plain text to the system clipboard.
func WriteClipboardText(text string) {
	mygo.Clipboard.WriteText(text)
}

func LocaleOverridden() bool { return os.Getenv("MYGO_LOCALE") != "" }
func AgentSocket() string    { return os.Getenv("SSH_AUTH_SOCK") }

// DefaultKeyComment suggests the desktop account and machine name for the key dialog.
func DefaultKeyComment() (string, locales.Text) {
	current, err := user.Current()
	if err != nil {
		return "", locales.Concat(locales.Key("messageReadCurrentUsername"), locales.ErrorText(err))
	}
	hostname, err := os.Hostname()
	if err != nil {
		return "", locales.Concat(locales.Key("messageReadLocalHostname"), locales.ErrorText(err))
	}
	return current.Username + "@" + hostname, locales.Text{}
}
