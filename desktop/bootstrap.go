package main

import (
	"embed"
	"io/fs"
	"strings"

	mcpapp "github.com/zeroy1024/Burrow/core/app/mcp"
	"github.com/zeroy1024/Burrow/desktop/internal/shell"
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

func runDesktop(newMCPServer mcpapp.ServerFactory) error {
	return shell.Run(shell.Config{
		LicenseTexts: loadLicenseTexts(),
		NewMCPServer: newMCPServer,
	})
}
