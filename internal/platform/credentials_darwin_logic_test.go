package platform

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"
)

const testCredentialID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type recordedSecurity struct {
	ctx   context.Context
	stdin string
	args  []string
	calls int
}

func securityStub(result securityResult, record *recordedSecurity) securityRunner {
	return func(ctx context.Context, stdin string, args []string) securityResult {
		if record != nil {
			*record = recordedSecurity{ctx: ctx, stdin: stdin, args: args, calls: 1}
		}
		return result
	}
}

func TestKeychainGetReturnsSecretWithoutArgvLeak(t *testing.T) {
	secret := []byte("synthetic-keychain-secret")
	record := &recordedSecurity{}
	run := securityStub(securityResult{stdout: append(append([]byte{}, secret...), '\n')}, record)
	got, err := keychainGet(context.Background(), run, testCredentialID)
	if err != nil || string(got) != string(secret) {
		t.Fatalf("got %q err %v", got, err)
	}
	want := []string{"find-generic-password", "-s", ServiceName, "-a", testCredentialID, "-w"}
	if strings.Join(record.args, " ") != strings.Join(want, " ") {
		t.Fatalf("args %v", record.args)
	}
	for _, arg := range record.args {
		if strings.Contains(arg, string(secret)) {
			t.Fatal("secret leaked into argv")
		}
	}
}

func TestKeychainGetTrailingNewlineVariants(t *testing.T) {
	for _, tc := range []struct{ stdout, want string }{
		{"secret\n", "secret"},
		{"secret\r\n", "secret"},
		{"secret", "secret"},
		{"a\nb\n", "a\nb"},
		{"line1\r\nline2\n", "line1\r\nline2"},
	} {
		got, err := keychainGet(context.Background(), securityStub(securityResult{stdout: []byte(tc.stdout)}, nil), testCredentialID)
		if err != nil || string(got) != tc.want {
			t.Fatalf("%q: got %q err %v", tc.stdout, got, err)
		}
	}
}

func TestKeychainGetNotFoundAndFailures(t *testing.T) {
	notFound := []securityResult{
		{err: context.DeadlineExceeded, exitCode: securityNotFoundExit},
		{err: context.DeadlineExceeded, exitCode: securityNotFoundExit, stderr: "security: SecKeychainSearch could not be found."},
		{err: context.Canceled, stderr: "security: The specified item could not be found in the keychain."},
	}
	for _, result := range notFound {
		if _, err := keychainGet(context.Background(), securityStub(result, nil), testCredentialID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	}
	other := []securityResult{
		{err: context.DeadlineExceeded, exitCode: 45},
		{err: context.Canceled},
		{err: context.DeadlineExceeded, exitCode: -1, stderr: "security: access denied"},
	}
	for _, result := range other {
		if _, err := keychainGet(context.Background(), securityStub(result, nil), testCredentialID); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable, got %v", err)
		}
	}
}

func TestKeychainGetRejectsInvalidSecrets(t *testing.T) {
	for _, stdout := range []string{"", "\n", "\r\n", strings.Repeat("x", maxCredentialBytes+1), "synthetic\x00secret"} {
		if _, err := keychainGet(context.Background(), securityStub(securityResult{stdout: []byte(stdout)}, nil), testCredentialID); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("accepted %d-byte secret: %v", len(stdout), err)
		}
	}
	if _, err := keychainGet(context.Background(), securityStub(securityResult{stdout: []byte(strings.Repeat("x", maxCredentialBytes))}, nil), testCredentialID); err != nil {
		t.Fatalf("boundary 4096 rejected: %v", err)
	}
}

func TestKeychainGetRejectsInvalidIDWithoutInvocation(t *testing.T) {
	record := &recordedSecurity{}
	run := securityStub(securityResult{stdout: []byte("x")}, record)
	for _, id := range []string{"", "short", strings.ToUpper(testCredentialID), testCredentialID + "g", testCredentialID + testCredentialID} {
		if _, err := keychainGet(context.Background(), run, id); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("accepted id %q: %v", id, err)
		}
	}
	if record.calls != 0 {
		t.Fatal("runner invoked with invalid id")
	}
}

func TestKeychainGetHonorsCancelledAndTimedOutContext(t *testing.T) {
	record := &recordedSecurity{}
	run := securityStub(securityResult{stdout: []byte("late")}, record)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := keychainGet(ctx, run, testCredentialID); !errors.Is(err, context.Canceled) || record.calls != 0 {
		t.Fatalf("cancelled: %v %d", err, record.calls)
	}
	blocking := func(ctx context.Context, stdin string, args []string) securityResult {
		<-ctx.Done()
		return securityResult{err: ctx.Err()}
	}
	timeout, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if _, err := keychainGet(timeout, blocking, testCredentialID); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("timeout: %v", err)
	}
}

func TestKeychainSetBuildsStdinHexAndNeverLeaksArgv(t *testing.T) {
	secret := []byte("synthetic 设备解锁 \xf0\x9f\x94\x90")
	record := &recordedSecurity{}
	if err := keychainSet(context.Background(), securityStub(securityResult{}, record), testCredentialID, secret); err != nil {
		t.Fatal(err)
	}
	encoded := hex.EncodeToString(secret)
	want := "add-generic-password -U -s " + ServiceName + " -a " + testCredentialID + " -X " + encoded + "\n"
	if record.stdin != want {
		t.Fatalf("stdin %q", record.stdin)
	}
	if strings.Join(record.args, " ") != "-i" {
		t.Fatalf("args %v", record.args)
	}
	if strings.Count(record.stdin, "\n") != 1 {
		t.Fatal("stdin must be a single command line")
	}
	if strings.Contains(record.stdin, string(secret)) {
		t.Fatal("raw secret on stdin")
	}
	for _, arg := range record.args {
		if strings.Contains(arg, string(secret)) || strings.Contains(arg, encoded) {
			t.Fatal("secret in argv")
		}
	}
	if encoded != strings.ToLower(encoded) {
		t.Fatal("hex must be lowercase")
	}
}

func TestKeychainSetFailsOnExitErrorOrStderr(t *testing.T) {
	for _, result := range []securityResult{
		{err: context.Canceled, exitCode: 45},
		{stderr: "security: SecKeychainAddGenericPassword: The user name or passphrase you entered is not correct."},
		{err: context.Canceled},
	} {
		if err := keychainSet(context.Background(), securityStub(result, nil), testCredentialID, []byte("synthetic")); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable, got %v", err)
		}
	}
	if err := keychainSet(context.Background(), securityStub(securityResult{}, nil), testCredentialID, []byte("synthetic")); err != nil {
		t.Fatal(err)
	}
}

func TestKeychainSetRejectsInvalidInputWithoutInvocation(t *testing.T) {
	record := &recordedSecurity{}
	run := securityStub(securityResult{}, record)
	for _, value := range []string{"", strings.Repeat("x", maxCredentialBytes+1), "a\x00b", "a\nb", "a\rb", "a\tb", "a\x7fb"} {
		if err := keychainSet(context.Background(), run, testCredentialID, []byte(value)); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("accepted value %q: %v", value, err)
		}
	}
	for _, id := range []string{"", "tooshort", strings.ToUpper(testCredentialID)} {
		if err := keychainSet(context.Background(), run, id, []byte("synthetic")); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("accepted id %q: %v", id, err)
		}
	}
	if record.calls != 0 {
		t.Fatal("runner invoked with invalid input")
	}
	boundary := strings.Repeat("x", maxCredentialBytes)
	if err := keychainSet(context.Background(), run, testCredentialID, []byte(boundary)); err != nil {
		t.Fatalf("boundary 4096 rejected: %v", err)
	}
	if record.calls != 1 {
		t.Fatalf("valid boundary value never reached the runner: %d", record.calls)
	}
}

func TestKeychainDeleteIdempotentOnNotFound(t *testing.T) {
	for _, result := range []securityResult{
		{},
		{err: context.DeadlineExceeded, exitCode: securityNotFoundExit},
		{err: context.Canceled, stderr: "security: SecKeychainSearch could not be found."},
	} {
		if err := keychainDelete(context.Background(), securityStub(result, nil), testCredentialID); err != nil {
			t.Fatalf("delete not idempotent: %v", err)
		}
	}
	for _, result := range []securityResult{
		{err: context.DeadlineExceeded, exitCode: 45},
		{err: context.Canceled},
	} {
		if err := keychainDelete(context.Background(), securityStub(result, nil), testCredentialID); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable, got %v", err)
		}
	}
	record := &recordedSecurity{}
	if err := keychainDelete(context.Background(), securityStub(securityResult{}, record), testCredentialID); err != nil {
		t.Fatal(err)
	}
	if strings.Join(record.args, " ") != "delete-generic-password -s "+ServiceName+" -a "+testCredentialID {
		t.Fatalf("args %v", record.args)
	}
	record = &recordedSecurity{}
	for _, id := range []string{"", "tooshort", "has-dash"} {
		if err := keychainDelete(context.Background(), securityStub(securityResult{}, record), id); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("accepted id %q: %v", id, err)
		}
	}
	if record.calls != 0 {
		t.Fatal("runner invoked with invalid id")
	}
}
