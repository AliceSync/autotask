package buildinfo

import "testing"

func TestUserAgent(t *testing.T) {
	for _, version := range []string{"3.10.0", "3.10.7-rc.4"} {
		if got := userAgent(version); got != "AutoTask/3.10" {
			t.Errorf("%s: %s", version, got)
		}
	}
}
