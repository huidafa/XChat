package ui

import "testing"

func TestSettingsDraftEqual(t *testing.T) {
	base := settingsDraft{
		auto:    true,
		dir:     `C:\dl`,
		port:    "24256",
		startup: false,
		seeds:   []string{"10.22.1.1", "10.22.2.1-10.22.2.254"},
	}
	same := settingsDraft{
		auto:    true,
		dir:     `C:\dl`,
		port:    "24256",
		startup: false,
		seeds:   []string{"10.22.1.1", "10.22.2.1-10.22.2.254"},
	}
	if !settingsDraftEqual(base, same) {
		t.Fatal("identical drafts must compare equal")
	}
	diffs := []settingsDraft{
		{auto: false, dir: `C:\dl`, port: "24256", startup: false, seeds: []string{"10.22.1.1", "10.22.2.1-10.22.2.254"}},
		{auto: true, dir: `D:\dl`, port: "24256", startup: false, seeds: []string{"10.22.1.1", "10.22.2.1-10.22.2.254"}},
		{auto: true, dir: `C:\dl`, port: "24257", startup: false, seeds: []string{"10.22.1.1", "10.22.2.1-10.22.2.254"}},
		{auto: true, dir: `C:\dl`, port: "24256", startup: true, seeds: []string{"10.22.1.1", "10.22.2.1-10.22.2.254"}},
		{auto: true, dir: `C:\dl`, port: "24256", startup: false, seeds: []string{"10.22.2.1-10.22.2.254", "10.22.1.1"}},
		{auto: true, dir: `C:\dl`, port: "24256", startup: false, seeds: []string{"10.22.1.1"}},
	}
	for i, d := range diffs {
		if settingsDraftEqual(base, d) {
			t.Fatalf("case %d: drafts differing in one field must not compare equal: %+v", i, d)
		}
	}
}
