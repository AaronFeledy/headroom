package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"regexp"
	"runtime"
	"sync"
	"time"

	"golang.org/x/text/unicode/norm"
)

// Keychain reads Claude Code's item without changing the operating system store.
type Keychain interface {
	Read(context.Context, string) ([]byte, error)
}

type commandRunner func(context.Context, string, ...string) ([]byte, int, error)

type systemKeychain struct {
	run            commandRunner
	account        string
	file           string
	resolveAccount func() string
}

// SystemKeychain returns the read-only macOS adapter. Other platforms have none.
func SystemKeychain() Keychain {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return newSystemKeychain(runSecurity, user.Current)
}

func newSystemKeychain(run commandRunner, current func() (*user.User, error)) systemKeychain {
	return systemKeychain{run: run, resolveAccount: sync.OnceValue(func() string {
		return keychainAccount(os.Getenv("USER"), current)
	})}
}

func runSecurity(ctx context.Context, path string, args ...string) ([]byte, int, error) {
	output, err := exec.CommandContext(ctx, path, args...).Output()
	code := 0
	if err != nil {
		code = -1
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		}
	}
	return output, code, err
}

var keychainAccountSafe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

func keychainAccount(name string, current func() (*user.User, error)) string {
	if name == "" {
		if info, err := current(); err == nil {
			name = info.Username
		}
	}
	if !keychainAccountSafe.MatchString(name) {
		return "claude-code-user"
	}
	return name
}

const defaultKeychainService = "Claude Code-credentials"

func keychainService(configDir string) string {
	if configDir == "" {
		return defaultKeychainService
	}
	return accountKeychainService(configDir)
}

func accountKeychainService(configDir string) string {
	hash := sha256.Sum256([]byte(norm.NFC.String(configDir)))
	return defaultKeychainService + "-" + hex.EncodeToString(hash[:4])
}

func (k systemKeychain) Read(ctx context.Context, service string) ([]byte, error) {
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	account := k.account
	if k.resolveAccount != nil {
		account = k.resolveAccount()
	}
	args := []string{"find-generic-password", "-a", account, "-w", "-s", service}
	if k.file != "" {
		args = append(args, k.file)
	}
	output, code, err := k.run(readCtx, "/usr/bin/security", args...)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(readCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return nil, fmt.Errorf("keychain timed out: %w", ErrKeychainUnavailable)
	}
	if err != nil || code != 0 {
		switch code {
		case 44:
			return nil, ErrCredentialsMissing
		case 36:
			return nil, ErrKeychainLocked
		default:
			return nil, fmt.Errorf("keychain exit %d: %w", code, ErrKeychainUnavailable)
		}
	}
	output = bytes.TrimSpace(output)
	if !json.Valid(output) {
		if decoded, err := hex.DecodeString(string(output)); err == nil && json.Valid(decoded) {
			output = decoded
		}
	}
	return output, nil
}
