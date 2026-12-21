//go:build !windows

package app

import "context"

func hasLocalDrives() bool { return false }

func listLocalDrives(context.Context) ([]FileItem, error) { return nil, nil }
