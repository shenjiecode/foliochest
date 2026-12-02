// Pure macOS Keychain helper logic shared with cross-OS unit tests: command
// building, stdin formatting, and exit/stderr interpretation. No build tag so
// Linux CI exercises the exact rules the darwin binary depends on.

package platform

import (
	"bytes"
	"context"
	"encoding/hex"
	"strings"
)

// securityCommand is the absolute system binary; never resolved from PATH.
const securityCommand = "/usr/bin/security"

// securityNotFoundExit is /usr/bin/security's exit status for errSecItemNotFound.
const securityNotFoundExit = 44

const maxCredentialBytes = 4096

// securityRunner executes one security invocation. The darwin implementation
// shells out to securityCommand; tests inject a stub returning securityResult.
type securityRunner func(ctx context.Context, stdin string, args []string) securityResult

type securityResult struct {
	stdout []byte
	stderr string
	err    error
	// exitCode is only meaningful for a completed process; it stays 0 for
	// start failures, cancellations, and signals.
	exitCode int
}

// securityNotFound reports whether security said the item simply does not
// exist: exit status 44, or the matching message on stderr.
func securityNotFound(result securityResult) bool {
	if result.err == nil {
		return false
	}
	if result.exitCode == securityNotFoundExit {
		return true
	}
	return strings.Contains(result.stderr, "could not be found")
}

func keychainGet(ctx context.Context, run securityRunner, id string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validCredentialID(id) {
		return nil, ErrUnavailable
	}
	// -w prints the secret on stdout; service and account are not secrets, so
	// the command line stays safe for ps.
	result := run(ctx, "", []string{"find-generic-password", "-s", ServiceName, "-a", id, "-w"})
	if result.err != nil {
		if securityNotFound(result) {
			return nil, ErrNotFound
		}
		return nil, ErrUnavailable
	}
	return keychainSecret(result.stdout)
}

func keychainSet(ctx context.Context, run securityRunner, id string, value []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validCredentialID(id) || !validKeychainValue(value) {
		return ErrUnavailable
	}
	// security -i reads the command from stdin so the secret never appears in
	// process argv (visible in ps). -U updates an existing item.
	result := run(ctx, addGenericPasswordInput(id, value), []string{"-i"})
	// security -i can exit 0 while still reporting the failed write on stderr,
	// so an empty stderr is part of the success contract.
	if result.err != nil || strings.TrimSpace(result.stderr) != "" {
		return ErrUnavailable
	}
	return nil
}

func keychainDelete(ctx context.Context, run securityRunner, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validCredentialID(id) {
		return ErrUnavailable
	}
	result := run(ctx, "", []string{"delete-generic-password", "-s", ServiceName, "-a", id})
	if result.err != nil {
		// Missing items make deletion idempotent, like the other platforms.
		if securityNotFound(result) {
			return nil
		}
		return ErrUnavailable
	}
	return nil
}

// keychainSecret strips the single trailing newline security appends and
// rejects anything that cannot be a FolioChest device secret.
func keychainSecret(stdout []byte) ([]byte, error) {
	secret := stdout
	if n := len(secret); n > 0 && secret[n-1] == '\n' {
		secret = secret[:n-1]
		if n = len(secret); n > 0 && secret[n-1] == '\r' {
			secret = secret[:n-1]
		}
	}
	if len(secret) == 0 || len(secret) > maxCredentialBytes || bytes.IndexByte(secret, 0) >= 0 {
		clear(secret)
		return nil, ErrUnavailable
	}
	return secret, nil
}

// validKeychainValue refuses empty, oversized, or control-character secrets so
// the hex-encoded stdin line stays one well-formed security command.
func validKeychainValue(value []byte) bool {
	if len(value) == 0 || len(value) > maxCredentialBytes {
		return false
	}
	for _, b := range value {
		if b < 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}

// addGenericPasswordInput formats the security -i command line. Service name
// and credential id are validated identifiers; the secret only appears as
// lowercase hex on stdin, never in argv.
func addGenericPasswordInput(id string, value []byte) string {
	return "add-generic-password -U -s " + ServiceName + " -a " + id + " -X " + hex.EncodeToString(value) + "\n"
}
