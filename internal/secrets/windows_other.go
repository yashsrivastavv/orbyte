//go:build !windows

package secrets

func windowsKeychain() Keychain { return noKeychain{} }
