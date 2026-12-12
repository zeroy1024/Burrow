// Package desktop is the thin native desktop entrypoint that embeds bundled
// third-party license texts and launches internal/desktop/shell.
package desktop

import (
	"embed"
	"io/fs"
	"strings"

	mcpapp "github.com/zeroy1024/Burrow/internal/app/mcp"
	"github.com/zeroy1024/Burrow/internal/desktop/shell"
)

//go:embed licenses/*.txt
var bundledLicenses embed.FS

func loadLicenseTexts() map[string]string {
	entries, err := fs.ReadDir(bundledLicenses, "licenses")
	if err != nil {
		return nil
	}
	texts := make(map[string]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".txt") {
			continue
		}
		data, err := bundledLicenses.ReadFile("licenses/" + entry.Name())
		if err != nil {
			continue
		}
		key := strings.TrimSuffix(entry.Name(), ".txt")
		texts[key] = strings.TrimSpace(string(data))
	}
	return texts
}

// Run starts the native desktop application and its main window.
func Run(newMCPServer mcpapp.ServerFactory) error {
	return shell.Run(shell.Config{
		LicenseTexts: loadLicenseTexts(),
		NewMCPServer: newMCPServer,
	})
}
