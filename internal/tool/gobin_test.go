package tool

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetGoEnvQueriesOnce(t *testing.T) {
	var calls [][]string
	env := func(args ...string) (string, error) {
		calls = append(calls, args)
		return `{"GOBIN":"","GOPATH":"/home/user/go","GOVERSION":"go1.27.5"}`, nil
	}

	got, err := getGoEnv(env)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Gobin != filepath.Join("/home/user/go", "bin") {
		t.Errorf("Gobin = %q, want GOPATH/bin", got.Gobin)
	}
	if got.GoVersion != "go1.27.5" {
		t.Errorf("GoVersion = %q, want go1.27.5", got.GoVersion)
	}
	if len(calls) != 1 || strings.Join(calls[0], " ") != "env -json GOBIN GOPATH GOVERSION" {
		t.Errorf("calls = %v, want exactly one combined go env query", calls)
	}
}

func TestGetGoEnvQueryFailure(t *testing.T) {
	env := func(args ...string) (string, error) {
		return "", errors.New("boom")
	}
	_, err := getGoEnv(env)
	if !errors.Is(err, ErrGobinResolution) {
		t.Fatalf("expected ErrGobinResolution, got %v", err)
	}
	if !strings.Contains(err.Error(), "failed to query Go environment") {
		t.Errorf("error = %q, want query context", err)
	}
}

func TestParseGoEnv(t *testing.T) {
	tests := []struct {
		name       string
		out        string
		wantGobin  string
		wantGoVer  string
		wantErrHas string
	}{
		{
			name:      "GOBIN wins",
			out:       `{"GOBIN":"/custom/bin","GOPATH":"/home/user/go","GOVERSION":"go1.27.5"}`,
			wantGobin: "/custom/bin",
			wantGoVer: "go1.27.5",
		},
		{
			name:      "GOPATH fallback",
			out:       `{"GOBIN":"","GOPATH":"/home/user/go","GOVERSION":"go1.27.5"}`,
			wantGobin: filepath.Join("/home/user/go", "bin"),
			wantGoVer: "go1.27.5",
		},
		{
			name:      "multi-entry GOPATH uses first entry",
			out:       `{"GOBIN":"","GOPATH":"/first` + string(os.PathListSeparator) + `/second"}`,
			wantGobin: filepath.Join("/first", "bin"),
		},
		{
			name:      "empty GOPATH entries skipped",
			out:       `{"GOBIN":"","GOPATH":"` + string(os.PathListSeparator) + `/second"}`,
			wantGobin: filepath.Join("/second", "bin"),
		},
		{
			name:      "whitespace trimmed",
			out:       `{"GOBIN":" /custom/bin\n","GOVERSION":" go1.27.5\n"}`,
			wantGobin: "/custom/bin",
			wantGoVer: "go1.27.5",
		},
		{
			name:       "empty GOBIN and GOPATH",
			out:        `{"GOBIN":"","GOPATH":""}`,
			wantErrHas: "GOPATH is not set and GOBIN is empty",
		},
		{
			name:       "only separators",
			out:        `{"GOBIN":"","GOPATH":"` + string(os.PathListSeparator) + `"}`,
			wantErrHas: "GOPATH is not set and GOBIN is empty",
		},
		{
			name:       "invalid JSON",
			out:        `not json`,
			wantErrHas: "failed to parse Go environment",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseGoEnv(tt.out)
			if tt.wantErrHas != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErrHas)
				}
				if !errors.Is(err, ErrGobinResolution) {
					t.Errorf("expected ErrGobinResolution, got %v", err)
				}
				if !strings.Contains(err.Error(), tt.wantErrHas) {
					t.Errorf("error = %q, want substring %q", err, tt.wantErrHas)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Gobin != tt.wantGobin {
				t.Errorf("Gobin = %q, want %q", got.Gobin, tt.wantGobin)
			}
			if got.GoVersion != tt.wantGoVer {
				t.Errorf("GoVersion = %q, want %q", got.GoVersion, tt.wantGoVer)
			}
		})
	}
}
