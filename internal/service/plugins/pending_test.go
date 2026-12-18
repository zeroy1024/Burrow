package plugins

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
)

func signedSource(t *testing.T, key ed25519.PrivateKey, r plugin.Release, preview bool, issued int64, counts map[string]int) Source {
	t.Helper()
	_, body := fixturePack(t, key, r, "", false)
	archive := plugin.File{Name: r.ArchiveName(), Size: int64(len(body)), SHA256: digest(body)}
	raw := sign(t, key, "index", plugin.Index{Target: r.Target, Issued: issued, Expires: issued + 3600, Artifacts: []plugin.Artifact{{Release: r, Archive: archive}}})
	return Source{Preview: preview, Fetch: func(_ context.Context, name string) (io.ReadCloser, error) {
		if counts != nil {
			counts[name]++
		}
		switch name {
		case plugin.IndexName(r.Target):
			return io.NopCloser(bytes.NewReader(raw)), nil
		case archive.Name:
			return io.NopCloser(bytes.NewReader(body)), nil
		default:
			t.Fatal(name)
			return nil, plugin.ErrInvalid
		}
	}}
}

func TestChannelWatermarksAndSingleDownload(t *testing.T) {
	ctx := t.Context()
	m, key := fixture(t)
	now := time.Now().Unix()
	stable, preview := release("1.0.0"), release("2.0.0")
	if err := m.Refresh(ctx, signedSource(t, key, preview, true, now, nil)); err != nil {
		t.Fatal(err)
	}
	for _, info := range m.List(false) {
		if info.Latest != "" || info.Unavailable {
			t.Fatal("preview listing visible in stable channel", info)
		}
	}
	counts := map[string]int{}
	var review *Review
	if err := m.Download(ctx, stable.ID, signedSource(t, key, stable, false, now-200, counts)); !errors.As(err, &review) || m.Enabled(stable.ID) {
		t.Fatal("stable blocked by preview", err)
	}
	if err := m.ConfirmInstall(ctx, stable.ID, "install", "", *review, false); err != nil || !m.Enabled(stable.ID) {
		t.Fatal(err)
	}
	if len(counts) != 2 || counts[plugin.IndexName(stable.Target)] != 1 || counts[stable.ArchiveName()] != 1 {
		t.Fatal("unexpected network requests", counts)
	}
	if err := m.ConfirmInstall(ctx, stable.ID, "install", "", *review, false); err == nil {
		t.Fatal("approval replay")
	}
	next := New(filepath.Dir(m.root), nil, nil)
	if err := next.Load(ctx); err != nil {
		t.Fatal(err)
	}
	for _, source := range []Source{signedSource(t, key, preview, true, now-1, nil), signedSource(t, key, stable, false, now-201, nil)} {
		if err := next.Refresh(ctx, source); !errors.Is(err, plugin.ErrInvalid) {
			t.Fatal("accepted stale catalog", err)
		}
	}
	if err := next.Download(WithApproval(ctx, func(Review) bool { return true }), preview.ID, signedSource(t, key, preview, true, now, nil)); err != nil {
		t.Fatal(err)
	}
	if err := next.Download(ctx, stable.ID, signedSource(t, key, stable, false, now-100, nil)); !errors.Is(err, plugin.ErrInvalid) {
		t.Fatal("channel switch bypassed version floor", err)
	}
}

func TestPendingInstallBoundToReviewedFiles(t *testing.T) {
	for _, scenario := range []string{"replace-source", "replace-stage", "change-review", "cancel", "lock", "expired", "superseded", "cancel-context"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			m, key := fixture(t)
			r := release("1.0.0")
			path, _ := fixturePack(t, key, r, "", false)
			var review *Review
			if err := m.Import(ctx, path); !errors.As(err, &review) {
				t.Fatal(err)
			}
			stage := review.pending.stage
			switch scenario {
			case "replace-source":
				_, other := fixturePack(t, key, release("2.0.0"), "", false)
				if err := os.WriteFile(path, other, 0600); err != nil {
					t.Fatal(err)
				}
			case "replace-stage":
				if err := os.WriteFile(filepath.Join(stage, r.Executable()), bytes.Repeat([]byte("x"), len(r.Executable()+r.Version)), 0700); err != nil {
					t.Fatal(err)
				}
			case "change-review":
				review.Revision = "different"
			case "cancel":
				review.Discard()
			case "lock":
				m.StopAll()
			case "expired":
				review.pending.expires = time.Now().Add(-time.Minute)
			case "superseded":
				var newer *Review
				if err := m.Import(ctx, path); !errors.As(err, &newer) {
					t.Fatal(err)
				}
				defer newer.Discard()
			case "cancel-context":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			err := m.ConfirmInstall(ctx, "", "import", path, *review, false)
			if scenario == "replace-source" {
				if err != nil || m.state.Entries[r.ID].Current.Version != r.Version {
					t.Fatal("did not install the reviewed copy", err)
				}
			} else if err == nil || m.Enabled(r.ID) {
				t.Fatal("invalid approval accepted")
			}
			if _, err := os.Stat(stage); !os.IsNotExist(err) {
				t.Fatal("staging directory leaked", err)
			}
		})
	}
}

func TestPendingInstallRejectsChangedCatalog(t *testing.T) {
	m, key := fixture(t)
	ctx := t.Context()
	now := time.Now().Unix()
	r := release("1.0.0")
	var review *Review
	if err := m.Download(ctx, r.ID, signedSource(t, key, r, false, now-10, nil)); !errors.As(err, &review) {
		t.Fatal(err)
	}
	if err := m.Refresh(ctx, signedSource(t, key, release("2.0.0"), false, now, nil)); err != nil {
		t.Fatal(err)
	}
	if err := m.ConfirmInstall(ctx, r.ID, "install", "", *review, false); !errors.Is(err, plugin.ErrInvalid) || m.Enabled(r.ID) {
		t.Fatal("stale catalog commit", err)
	}
}
