package services

import "testing"

// Verifies the version-move detector covers the cases that decide whether the
// provisioner should run a clean reinstall on the next start.
func TestModpackVersionMoved(t *testing.T) {
	cases := []struct {
		name     string
		prev     string
		request  string
		pinned   bool
		expected bool
	}{
		{"no change unpinned", "", "", false, false},
		{"no change pinned", "v1", "v1", true, false},
		{"pin changes version", "v1", "v2", true, true},
		{"unpin a pinned version", "v1", "latest", false, true},
		{"pin from unpinned", "", "v1", true, true},
		{"latest sentinel treated as unpinned", "v1", "latest", false, true},
		{"empty request with prior pin", "v1", "", false, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := modpackVersionMoved(c.prev, c.request, c.pinned)
			if got != c.expected {
				t.Errorf("modpackVersionMoved(%q, %q, %v) = %v, want %v",
					c.prev, c.request, c.pinned, got, c.expected)
			}
		})
	}
}
