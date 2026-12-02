//go:build darwin

package platform

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

type nativeCredentials struct{}

func NativeCredentials() Credentials { return nativeCredentials{} }
func CredentialProviderName() string { return "macOS 钥匙串（仅本机登录钥匙串）" }

// execSecurity runs /usr/bin/security once and keeps stdout, stderr, and the
// exit status separate so the shared logic can interpret every failure mode.
func execSecurity(ctx context.Context, stdin string, args []string) securityResult {
	cmd := exec.CommandContext(ctx, securityCommand, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := securityResult{stderr: stderr.String(), err: err}
	if err == nil {
		result.stdout = stdout.Bytes()
		return result
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		result.exitCode = exit.ExitCode()
	}
	return result
}

func (nativeCredentials) Get(ctx context.Context, id string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return keychainGet(ctx, execSecurity, id)
}

func (nativeCredentials) Set(ctx context.Context, id string, value []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return keychainSet(ctx, execSecurity, id, value)
}

func (nativeCredentials) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return keychainDelete(ctx, execSecurity, id)
}
