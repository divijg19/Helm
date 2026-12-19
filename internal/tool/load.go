package tool

import (
	"errors"
	"fmt"
	"strings"
)

type InvalidBinary struct {
	Path  string
	Error error
}

// Message returns a stable, user-visible reason for why the binary could not
// be inspected. Error also wraps the underlying toolchain failure, so callers
// that need the cause (for example errors.Is on fs.ErrNotExist) can reach it;
// Message is the stable string renderers should present to users.
func (inv InvalidBinary) Message() string {
	if inv.Error == nil {
		return "unable to inspect binary"
	}
	msg := inv.Error.Error()
	prefix := ""
	switch {
	case errors.Is(inv.Error, ErrMissingBuildInfo):
		prefix = ErrMissingBuildInfo.Error()
	case errors.Is(inv.Error, ErrMissingPackagePath):
		prefix = ErrMissingPackagePath.Error()
	case errors.Is(inv.Error, ErrUnreadableEntry):
		prefix = ErrUnreadableEntry.Error()
	default:
		return "unable to inspect binary: " + msg
	}
	if msg == prefix {
		return prefix
	}
	// Keep the stable classification and only the final cause segment; the
	// full chain stays available through Error for errors.Is/errors.As.
	if i := strings.LastIndex(msg, ": "); i >= 0 {
		return prefix + ": " + msg[i+2:]
	}
	return prefix
}

type LoadResult struct {
	Tools   []Tool
	Invalid []InvalidBinary
}

func Load(gobin string) (LoadResult, error) {
	candidates, err := discover(gobin)
	if err != nil {
		return LoadResult{}, err
	}

	tools := make([]Tool, 0, len(candidates))
	invalids := make([]InvalidBinary, 0, len(candidates))

	for _, c := range candidates {
		if c.err != nil {
			invalids = append(invalids, InvalidBinary{
				Path:  c.path,
				Error: fmt.Errorf("%w: %w", ErrUnreadableEntry, c.err),
			})
			continue
		}
		t, err := inspect(c)
		if err != nil {
			// Both sentinels stay unwrappable: the classification sentinel
			// first for errors.Is, the underlying toolchain error second so
			// callers can still reach the real cause.
			invalids = append(invalids, InvalidBinary{
				Path:  c.path,
				Error: fmt.Errorf("%w: %w", ErrMissingBuildInfo, err),
			})
			continue
		}
		if !t.IsValid() {
			invalids = append(invalids, InvalidBinary{
				Path:  c.path,
				Error: ErrMissingPackagePath,
			})
			continue
		}
		tools = append(tools, t)
	}

	return LoadResult{Tools: tools, Invalid: invalids}, nil
}
