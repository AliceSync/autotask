// Command release-version reads git tag names, one per line, and prints
// the release plan as GitHub Actions step outputs. It never changes Git refs.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"autotask/internal/buildinfo"
)

type series [3]uint64

func (s series) String() string { return fmt.Sprintf("%d.%d.%d", s[0], s[1], s[2]) }

var pattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-rc\.([1-9][0-9]*))?$`)

// A zero RC number denotes a final release.
func parse(value string) (series, uint64, bool) {
	m := pattern.FindStringSubmatch(value)
	if m == nil {
		return series{}, 0, false
	}
	var n [4]uint64
	for i, field := range m[1:] {
		if field != "" {
			v, err := strconv.ParseUint(field, 10, 64)
			if err != nil {
				return series{}, 0, false
			}
			n[i] = v
		}
	}
	return series{n[0], n[1], n[2]}, n[3], true
}

type plan struct {
	version    string
	prerelease bool
	latest     bool
}

func resolve(channel, requested, source string, tags io.Reader) (plan, error) {
	if channel != "rc" && channel != "stable" {
		return plan{}, errors.New("发行渠道必须为 rc 或 stable")
	}
	automatic := requested == ""
	if automatic {
		requested = source
	} else {
		requested = strings.TrimPrefix(requested, "v")
	}
	base, rc, ok := parse(requested)
	if !ok || rc != 0 {
		return plan{}, errors.New("基础版本号应为 X.Y.Z，不含前导零或 RC 后缀")
	}

	released := make(map[series]bool)
	lastRC := make(map[series]uint64)
	var newest series
	scanner := bufio.NewScanner(tags)
	for scanner.Scan() {
		value, tagged := strings.CutPrefix(scanner.Text(), "v")
		if !tagged {
			continue
		}
		s, number, valid := parse(value)
		if !valid {
			continue
		}
		if automatic && slices.Compare(s[:], base[:]) > 0 {
			base = s
		}
		if number > 0 {
			lastRC[s] = max(lastRC[s], number)
		} else {
			released[s] = true
			if slices.Compare(s[:], newest[:]) > 0 {
				newest = s
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return plan{}, err
	}

	// Continue the highest pending series. After its stable tag, advance one patch.
	if released[base] {
		if !automatic {
			return plan{}, fmt.Errorf("v%s 已正式发布，不能重复使用", base)
		}
		if base[2] == math.MaxUint64 {
			return plan{}, errors.New("补丁版本号已达上限")
		}
		base[2]++
	}
	if channel == "rc" {
		if lastRC[base] == math.MaxUint64 {
			return plan{}, errors.New("RC 序号已达上限")
		}
		return plan{version: fmt.Sprintf("%s-rc.%d", base, lastRC[base]+1), prerelease: true}, nil
	}
	return plan{version: base.String(), latest: len(released) == 0 || slices.Compare(base[:], newest[:]) > 0}, nil
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "用法  git tag --list 'v*' | go run ./cmd/release-version rc|stable '基础版本号或空字符串'")
		os.Exit(2)
	}
	p, err := resolve(os.Args[1], os.Args[2], buildinfo.Version, os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("version=%s\nprerelease=%t\nlatest=%t\n", p.version, p.prerelease, p.latest)
}
