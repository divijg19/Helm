package tool

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const goEnvTimeout = 10 * time.Second

var ErrGobinResolution = errors.New("gobin resolution failed")

// goEnvFunc runs a `go env` query and returns its raw stdout plus any error.
// It exists as an injectable seam so resolution can be exercised
// deterministically without invoking the real Go toolchain.
type goEnvFunc func(args ...string) (string, error)

func defaultGoEnv(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), goEnvTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", args...).Output()
	if ctx.Err() == context.DeadlineExceeded {
		return string(out), fmt.Errorf("go env timed out after %s", goEnvTimeout)
	}
	return string(out), err
}

// GoEnv is the startup context resolved from one `go env` invocation.
type GoEnv struct {
	Gobin     string
	GoVersion string
}

// GetGoEnv resolves GOBIN (falling back to the first GOPATH entry's bin
// directory) and the Go toolchain version in a single subprocess.
func GetGoEnv() (GoEnv, error) {
	return getGoEnv(defaultGoEnv)
}

func getGoEnv(env goEnvFunc) (GoEnv, error) {
	out, err := env("env", "-json", "GOBIN", "GOPATH", "GOVERSION")
	if err != nil {
		return GoEnv{}, fmt.Errorf("failed to query Go environment: %w", ErrGobinResolution)
	}
	return parseGoEnv(out)
}

// parseGoEnv applies the GOBIN→GOPATH fallback to one `go env -json` result.
func parseGoEnv(out string) (GoEnv, error) {
	var raw struct {
		GOBIN     string
		GOPATH    string
		GOVERSION string
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return GoEnv{}, fmt.Errorf("failed to parse Go environment: %w", ErrGobinResolution)
	}

	gobin := strings.TrimSpace(raw.GOBIN)
	if gobin == "" {
		// A GOPATH may list several directories; binaries install to the first
		// entry's bin directory, matching the go toolchain's own GOBIN default.
		// SplitList uses the platform list separator (colon, semicolon on
		// Windows); empty entries carry no directory and are skipped.
		for _, entry := range filepath.SplitList(raw.GOPATH) {
			if entry == "" {
				continue
			}
			gobin = filepath.Join(entry, "bin")
			break
		}
	}
	if gobin == "" {
		return GoEnv{}, fmt.Errorf("GOPATH is not set and GOBIN is empty: %w", ErrGobinResolution)
	}

	return GoEnv{Gobin: gobin, GoVersion: strings.TrimSpace(raw.GOVERSION)}, nil
}
