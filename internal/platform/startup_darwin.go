//go:build darwin

package platform

func (s *NativeStartup) Status() (StartupStatus, error) { return s.darwinStatus() }

// Set keeps the plist file as the single source of truth; see darwinSet for
// the recovery and no-launchctl rules shared with the cross-OS tests.
func (s *NativeStartup) Set(enabled bool) error { return s.darwinSet(enabled) }
