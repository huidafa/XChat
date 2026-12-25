package ui

import "testing"

func TestAnalyzeSeedStructuredFormats(t *testing.T) {
	cases := []struct {
		raw       string
		kind      seedKind
		editable  bool
		wantStart [4]int
		wantEnd   [4]int
		wantPort  string
	}{
		{"192.168.2.20", seedKindSingle, true, [4]int{192, 168, 2, 20}, [4]int{192, 168, 2, 20}, ""},
		{"192.168.2.20:24256", seedKindSingle, true, [4]int{192, 168, 2, 20}, [4]int{192, 168, 2, 20}, "24256"},
		{"192.168.2.0/24", seedKindRange, true, [4]int{192, 168, 2, 1}, [4]int{192, 168, 2, 254}, ""},
		{"192.168.2.0/24:25000", seedKindRange, true, [4]int{192, 168, 2, 1}, [4]int{192, 168, 2, 254}, "25000"},
		{"10.0.0.0/30", seedKindRange, true, [4]int{10, 0, 0, 1}, [4]int{10, 0, 0, 2}, ""},
		{"192.168.2.*", seedKindRange, true, [4]int{192, 168, 2, 1}, [4]int{192, 168, 2, 254}, ""},
		{"192.168.2.10-20", seedKindRange, true, [4]int{192, 168, 2, 10}, [4]int{192, 168, 2, 20}, ""},
		{"192.168.2.10-192.168.2.20:24256", seedKindRange, true, [4]int{192, 168, 2, 10}, [4]int{192, 168, 2, 20}, "24256"},
		{"legacy-host.local:24257", seedKindLegacy, false, [4]int{}, [4]int{}, "24257"},
		{"192.168.2.300/24", seedKindLegacy, false, [4]int{}, [4]int{}, ""},
	}
	for _, tc := range cases {
		got := analyzeSeed(tc.raw)
		if got.kind != tc.kind || got.editable != tc.editable || got.start != tc.wantStart || got.end != tc.wantEnd || got.port != tc.wantPort {
			t.Errorf("analyzeSeed(%q) = kind=%v editable=%v start=%v end=%v port=%q, want kind=%v editable=%v start=%v end=%v port=%q",
				tc.raw, got.kind, got.editable, got.start, got.end, got.port,
				tc.kind, tc.editable, tc.wantStart, tc.wantEnd, tc.wantPort)
		}
	}
}

func TestCanonicalSeedAndEquivalence(t *testing.T) {
	if got := canonicalSeed(true, [4]int{192, 168, 2, 20}, [4]int{192, 168, 2, 20}, ""); got != "192.168.2.20" {
		t.Fatalf("single canonical = %q", got)
	}
	if got := canonicalSeed(true, [4]int{192, 168, 2, 20}, [4]int{192, 168, 2, 20}, "24256"); got != "192.168.2.20:24256" {
		t.Fatalf("single canonical with port = %q", got)
	}
	if got := canonicalSeed(false, [4]int{192, 168, 2, 1}, [4]int{192, 168, 2, 254}, ""); got != "192.168.2.1-192.168.2.254" {
		t.Fatalf("range canonical = %q", got)
	}
	if got := canonicalSeed(false, [4]int{10, 0, 0, 7}, [4]int{10, 0, 0, 7}, "25000"); got != "10.0.0.7:25000" {
		t.Fatalf("equal endpoints should save as a single address, got %q", got)
	}

	// Equivalent representations must be detected as duplicates by the popup.
	for _, pair := range [][2]string{
		{"192.168.2.0/24", "192.168.2.1-192.168.2.254"},
		{"192.168.2.*", "192.168.2.1-192.168.2.254"},
		{"192.168.2.10-20", "192.168.2.10-192.168.2.20"},
		{"10.0.0.5", "10.0.0.5:24256"},
	} {
		if !seedsEquivalent(pair[0], pair[1], 24256) {
			t.Errorf("seedsEquivalent(%q, %q) = false, want true", pair[0], pair[1])
		}
	}
	for _, pair := range [][2]string{
		{"10.0.0.5:24256", "10.0.0.5:25000"},
		{"192.168.2.1-192.168.2.10", "192.168.2.1-192.168.2.20"},
		{"192.168.2.1", "192.168.2.2"},
	} {
		if seedsEquivalent(pair[0], pair[1], 24256) {
			t.Errorf("seedsEquivalent(%q, %q) = true, want false", pair[0], pair[1])
		}
	}
}
