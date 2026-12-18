//go:build burrow_dev_plugins && !pluginintegration && !desktopintegration && !jumpserverintegration

package plugins

func integrationFixtures() bool { return false }
