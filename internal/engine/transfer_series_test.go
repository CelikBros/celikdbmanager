package engine

import "testing"

// A version check's older release series each name the series by their
// leading numbers and the least of it by their last, and each is older than
// the check's least: a series of one number, or one as new as the least or
// newer, is refused before any program runs.
func TestAVersionChecksSeriesAreOlderAndNamed(t *testing.T) {
	base := Command{Program: "p", Version: VersionCheck{Pattern: `^p ([0-9]+)\.([0-9]+)$`, Least: []int{17, 6}}}
	for _, c := range []struct {
		name   string
		series [][]int
		ok     bool
	}{
		{"none", nil, true},
		{"one older series", [][]int{{16, 10}}, true},
		{"several older series", [][]int{{14, 19}, {15, 14}, {16, 10}}, true},
		{"older by its first number only", [][]int{{16, 99}}, true},
		{"a series of one number", [][]int{{16}}, false},
		{"an empty series", [][]int{{}}, false},
		{"as new as the least", [][]int{{17, 6}}, false},
		{"newer than the least", [][]int{{18, 1}}, false},
		{"a newer one among older ones", [][]int{{16, 10}, {17, 9}}, false},
		{"one number, newer", [][]int{{18}}, false},
	} {
		cmd := base
		cmd.Version.Series = c.series
		if err := CheckCommand(cmd); (err == nil) != c.ok {
			t.Errorf("%s: %v, want taken %v", c.name, err, c.ok)
		}
	}
}
