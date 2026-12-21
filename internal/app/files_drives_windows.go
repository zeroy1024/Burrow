//go:build windows

package app

import (
	"context"

	"golang.org/x/sys/windows"
)

func hasLocalDrives() bool { return true }

func listLocalDrives(ctx context.Context) ([]FileItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil, err
	}
	return drivesFromBitmask(mask), nil
}
