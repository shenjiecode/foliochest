//go:build !linux && !windows

package platform

import "context"

// WatchSystem reports a permanently unsupported monitor: this platform build
// (e.g. zero-CGO macOS) has no native lock-screen observation, which is not
// the same as a runtime monitor failure on Linux/Windows.
func WatchSystem(ctx context.Context, emit func(SystemEvent)) {
	emit(SystemEvent{Unsupported: true})
	<-ctx.Done()
}
