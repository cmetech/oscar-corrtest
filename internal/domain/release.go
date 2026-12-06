package domain

import (
	"fmt"
	"regexp"
	"strconv"
)

// Release is a parsed OSCAR release label: YY.M.P with an optional -rcN.
// RC 0 means the final release, which sorts above all its release candidates.
type Release struct{ Year, Month, Patch, RC int }

var releasePattern = regexp.MustCompile(`^(\d{2})\.(\d{1,2})\.(\d+)(?:-rc([1-9]\d*))?$`)

// ParseRelease parses a release label such as 26.4.7 or 26.4.7-rc3.
func ParseRelease(label string) (Release, error) {
	m := releasePattern.FindStringSubmatch(label)
	if m == nil {
		return Release{}, fmt.Errorf("release label %q must be YY.M.P with optional -rcN, such as 26.4.7-rc3", label)
	}
	n := func(s string) int { v, _ := strconv.Atoi(s); return v }
	r := Release{Year: n(m[1]), Month: n(m[2]), Patch: n(m[3])}
	if m[4] != "" {
		r.RC = n(m[4])
	}
	if r.Month < 1 || r.Month > 12 {
		return Release{}, fmt.Errorf("release label %q has month %d; want 1-12", label, r.Month)
	}
	return r, nil
}

// Compare returns -1, 0 or 1. rc numbers order numerically; a final (RC 0)
// sorts above every rc of the same version.
func (r Release) Compare(o Release) int {
	for _, d := range [][2]int{{r.Year, o.Year}, {r.Month, o.Month}, {r.Patch, o.Patch}, {rcRank(r.RC), rcRank(o.RC)}} {
		if d[0] != d[1] {
			if d[0] < d[1] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func rcRank(rc int) int {
	if rc == 0 {
		return int(^uint(0) >> 1)
	}
	return rc
}
