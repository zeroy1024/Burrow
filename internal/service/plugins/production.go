//go:build !burrow_dev_plugins

package plugins

import "context"

func (m *Manager) Initialize(ctx context.Context) error { return m.Load(ctx) }
