//go:build !darwin && !linux

package desktop

func inheritedFrames() ([]byte, func()) { return nil, nil }
