package native

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
)

// buildInfo describes this binary and the machine it runs on, for bug reports.
// The compile host is not recorded by Go; GOOS/GOARCH/flags are the target's.
func buildInfo() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Runtime: %s %s/%s, %d CPUs\n", runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU())
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return b.String() + "No build information in this binary."
	}
	fmt.Fprintf(&b, "Built with: %s\n", info.GoVersion)
	for _, d := range info.Deps {
		if strings.HasPrefix(d.Path, "github.com/egoist/mygo") || d.Path == "github.com/kaliumsoft/Kalium3270" || d.Path == "github.com/kaliumsoft/Kalium5250" {
			if d.Replace != nil {
				fmt.Fprintf(&b, "%s: %s => %s (local replace)\n", d.Path, d.Version, d.Replace.Path)
			} else {
				fmt.Fprintf(&b, "%s: %s\n", d.Path, d.Version)
			}
		}
	}
	for _, kv := range info.Settings {
		switch kv.Key {
		case "vcs.revision", "vcs.time", "vcs.modified", "-tags", "-ldflags", "-gcflags", "-trimpath", "CGO_ENABLED", "GOOS", "GOARCH", "GOAMD64", "GOARM64":
			fmt.Fprintf(&b, "%s: %s\n", kv.Key, kv.Value)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
