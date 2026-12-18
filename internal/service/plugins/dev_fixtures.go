//go:build burrow_dev_plugins && (pluginintegration || desktopintegration || jumpserverintegration)

package plugins

import "testing"

func integrationFixtures() bool { return testing.Testing() }
