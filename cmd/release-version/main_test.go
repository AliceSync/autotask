package main

import (
	"strings"
	"testing"

	"autotask/internal/buildinfo"
)

func TestVersionFile(t *testing.T) {
	if _, _, ok := parse(buildinfo.Version); !ok {
		t.Fatalf("invalid embedded version %q", buildinfo.Version)
	}
}

func TestResolve(t *testing.T) {
	for _, tc := range []struct {
		name, channel, requested, tags string
		want                           plan
	}{
		{"first RC", "rc", "", "", plan{"2.2.0-rc.1", true, false}},
		{"first stable", "stable", "", "", plan{"2.2.0", false, true}},
		{"numeric RC order", "rc", "", "v2.2.0-rc.10\nv2.2.0-rc.9\nv2.1.0-rc.90", plan{"2.2.0-rc.11", true, false}},
		{"pending series", "stable", "", "v2.10.0-rc.2\nv2.9.9\nv2.9.10-rc.8", plan{"2.10.0", false, true}},
		{"next patch", "rc", "", "v2.2.0-rc.3\nv2.2.0", plan{"2.2.1-rc.1", true, false}},
		{"direct patch", "stable", "", "v2.10.10\nv2.9.19", plan{"2.10.11", false, true}},
		{"source ahead", "rc", "", "v1.9.9\nv2.1.0-rc.1", plan{"2.2.0-rc.1", true, false}},
		{"explicit base", "rc", "v2.3.0", "v3.0.0-rc.1\nv2.3.0-rc.5", plan{"2.3.0-rc.6", true, false}},
		{"maintenance release", "stable", "2.1.1", "v2.2.0\nv2.1.0", plan{"2.1.1", false, false}},
		{"zero", "stable", "0.0.0", "", plan{"0.0.0", false, true}},
		{"other tags", "stable", "", "2.5.0\nv2.9.0-beta.2\nv3.0\nv9.3.0-rc.0\nv02.4.0\nv3.0.1-rc.01", plan{"2.2.0", false, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolve(tc.channel, tc.requested, "2.2.0", strings.NewReader(tc.tags))
			if err != nil || got != tc.want {
				t.Fatalf("got %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestRejectInvalidPlan(t *testing.T) {
	for _, requested := range []string{
		"1.0", "v", "vv2.0.1", "1.2.03", "01.2.3", "2.0.0-rc.1", "1.0.0+local",
		" 2.0.0", "2.0.0\nlatest=true", "1.2.3/..", "18446744073709551616.0.0",
	} {
		if _, err := resolve("rc", requested, "2.2.0", strings.NewReader("")); err == nil {
			t.Errorf("accepted %q", requested)
		}
	}
	for _, tc := range []struct{ channel, requested, tags string }{
		{"nightly", "2.2.0", ""},
		{"stable", "2.2.0", "v2.2.0"},
		{"rc", "v2.2.0", "v2.2.0\nv2.2.0-rc.1"},
		{"stable", "", "v2.2.18446744073709551615"},
		{"rc", "", "v2.2.0-rc.18446744073709551615"},
	} {
		if _, err := resolve(tc.channel, tc.requested, "2.2.0", strings.NewReader(tc.tags)); err == nil {
			t.Errorf("accepted %+v", tc)
		}
	}
}
