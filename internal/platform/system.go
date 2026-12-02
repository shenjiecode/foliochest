package platform

// SystemEvent describes the current OS session.
// Lock is an edge (including resume/disconnect) that invalidates vault sessions.
// An unavailable provider must not be interpreted as an unlocked OS session.
// Unsupported is true only when the platform build has no native lock-screen
// monitor at all (e.g. zero-CGO macOS); it is never set on runtime monitor
// failures on Linux/Windows, which must keep failing closed.
type SystemEvent struct {
	Available   bool
	Unsupported bool
	Locked      bool
	Sleeping    bool
	Lock        bool
	Reason      string
}
