package domain

import "testing"

// AC-4: labels must parse as YY.M.P with optional -rcN.
func TestParseReleaseRejectsBadLabels(t *testing.T) {
	for _, bad := range []string{"", "26.4", "v26.4.7", "26.4.7-rc", "26.4.7-rc0", "26.13.1", "26.4.7-beta1", "2026.4.7", " 26.4.7"} {
		if _, err := ParseRelease(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	for _, good := range []string{"26.4.7", "26.4.7-rc3", "27.12.0-rc12"} {
		if _, err := ParseRelease(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
}

// AC-5: numeric rc order, final above its rcs.
func TestReleaseOrder(t *testing.T) {
	order := []string{"26.4.6", "26.4.7-rc2", "26.4.7-rc10", "26.4.7", "26.4.8-rc1", "26.10.0", "27.1.1"}
	for i := 1; i < len(order); i++ {
		a, _ := ParseRelease(order[i-1])
		b, _ := ParseRelease(order[i])
		if a.Compare(b) != -1 || b.Compare(a) != 1 || a.Compare(a) != 0 {
			t.Errorf("%s should sort below %s", order[i-1], order[i])
		}
	}
}
