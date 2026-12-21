package host

import (
	"errors"
	"testing"

	"github.com/egoist/mygo"
	"github.com/zeroy1024/Burrow/desktop/internal/updater"
)

func TestMyGoUpdaterAdapterContracts(t *testing.T) {
	var _ UpdaterBackend = MyGoUpdaterBackend{}

	if !errors.Is(ErrUpdatesDisabled, updater.ErrUpdatesDisabled) {
		t.Fatalf("ErrUpdatesDisabled does not match updater.ErrUpdatesDisabled")
	}

	got, err := ValidateUpdateMirror("https://mirror.example/")
	if err != nil || got != "https://mirror.example" {
		t.Fatalf("ValidateUpdateMirror = (%q, %v), want (https://mirror.example, nil)", got, err)
	}

	ConfigureUpdater(UpdateConfig{
		Prereleases: false,
		SystemProxy: true,
		Mirror:      "https://mirror.example",
	})

	// Unpackaged `go test` builds have self-updates disabled; verify sentinel bridging.
	if !(MyGoUpdaterBackend{}).Enabled() {
		_, err := (MyGoUpdaterBackend{}).Check(t.Context())
		if !errors.Is(err, updater.ErrUpdatesDisabled) || !errors.Is(err, mygo.ErrUpdatesDisabled) {
			t.Fatalf("MyGoUpdaterBackend.Check error = %v, want both updater.ErrUpdatesDisabled and mygo.ErrUpdatesDisabled", err)
		}
	}
}
