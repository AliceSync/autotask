// Package buildinfo exposes the version embedded in this build.
package buildinfo

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var rawVersion string

// Version includes the optional release candidate suffix.
var Version = strings.TrimSpace(rawVersion)

// UserAgent keeps the existing major.minor format without disclosing the patch or RC.
var UserAgent = userAgent(Version)

func userAgent(version string) string {
	parts := strings.SplitN(version, ".", 3)
	return "AutoTask/" + strings.Join(parts[:min(2, len(parts))], ".")
}
