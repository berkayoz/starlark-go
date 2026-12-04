package spell

import "testing"

func TestLevenshtein(t *testing.T) {
	for _, test := range []struct {
		x, y string
		want int
	}{
		{"", "", 0},
		{"", "abc", 3},
		{"abc", "abc", 0},
		{"abc", "abd", 1},
		{"abc", "ab", 1},
		{"abc", "abcd", 1},
		{"kitten", "sitting", 3},
		{"flaw", "lawn", 2},
		// An adjacent transposition is a single edit.
		{"nmae", "name", 1},
		{"ab", "ba", 1},
		{"replcias", "replicas", 1},
		{"abcd", "badc", 2},
		// Optimal string alignment: no substring is edited twice.
		{"ca", "abc", 3},
	} {
		for _, swap := range []bool{false, true} {
			x, y := test.x, test.y
			if swap {
				x, y = y, x
			}
			if got := levenshtein(x, y, 100); got != test.want {
				t.Errorf("levenshtein(%q, %q) = %d, want %d", x, y, got, test.want)
			}
		}
	}
}

func TestNearest(t *testing.T) {
	candidates := []string{"image", "name", "replicas", "append"}
	for _, test := range []struct{ x, want string }{
		{"nmae", "name"},
		{"imgae", "image"},
		{"apend", "append"},
		{"Name", "name"}, // case is ignored
		{"version", ""},  // nothing near
		{"n", ""},
	} {
		if got := Nearest(test.x, candidates); got != test.want {
			t.Errorf("Nearest(%q) = %q, want %q", test.x, got, test.want)
		}
	}
}
