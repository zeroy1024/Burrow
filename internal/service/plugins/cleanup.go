package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
)

// CreateTemp and MkdirTemp append a decimal uint32 to our private prefixes.
func temporaryName(name, prefix string) bool {
	tail, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return false
	}
	n, err := strconv.ParseUint(tail, 10, 32)
	return err == nil && strconv.FormatUint(n, 10) == tail
}

// Called only during the initial load, under the application's data directory
// lock, after validating all registry references and before accepting downloads.
func cleanupOrphans(root string, st state) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, r := range st.Entries {
		keep[r.Current.Slot], keep[r.Previous.Slot] = true, true
	}
	var failures []error
	for _, entry := range entries {
		name := entry.Name()
		if keep[name] || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		path := filepath.Join(root, name)
		switch {
		case entry.Type().IsRegular() && (temporaryName(name, ".package-") || temporaryName(name, ".state-")):
			err = os.Remove(path)
		case entry.IsDir():
			err = cleanupSlot(path, name)
		default:
			continue
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func cleanupSlot(path, name string) error {
	staging := temporaryName(name, ".install-")
	id, _, _ := strings.Cut(name, "-")
	if !staging && !(plugin.Known(id) && validSlot(id, name)) {
		return nil
	}
	files, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	// A partial extraction may have no manifest yet. Never recursively
	// remove an unexpected subdirectory or an unrelated file.
	allowed := []string{plugin.ManifestFile}
	for _, provider := range plugin.IDs() {
		if staging || provider == id {
			release := plugin.Release{ID: provider, Target: plugin.Target()}
			allowed = append(allowed, release.FilesRequired()...)
		}
	}
	for _, f := range files {
		if !f.Type().IsRegular() || !slices.Contains(allowed, f.Name()) {
			return nil
		}
	}
	for _, f := range files {
		if err := os.Remove(filepath.Join(path, f.Name())); err != nil {
			return err
		}
	}
	return os.Remove(path)
}
