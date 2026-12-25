package ui

import (
	"strings"
	"testing"
	"time"
	"unicode"

	"qingchat/internal/core"
)

// approxSmallTextWidth estimates pixel width for a.fonts.small (CJK ~12px, ASCII ~7px).
func approxSmallTextWidth(s string) float64 {
	w := 0.0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || strings.ContainsRune("（）·：–%", r) {
			w += 12
		} else {
			w += 7
		}
	}
	return w
}

func TestSettingsNetworkScanStatusLineOnlyTwoUserStates(t *testing.T) {
	now := time.Date(2026, 12, 23, 14, 0, 0, 0, time.Local)

	cases := []struct {
		name string
		st   core.ScanStatus
		want string
	}{
		{
			name: "disabled",
			st:   core.ScanStatus{IntranetEnabled: false, FriendTargetTotal: 32768},
			want: "自动扫描未开启",
		},
		{
			name: "initial-wait",
			st: core.ScanStatus{
				IntranetEnabled:     true,
				IntranetRound:       0,
				IntranetNextStartAt: now.Add(4 * time.Second),
			},
			want: "扫描完成，4秒后开启下一轮",
		},
		{
			name: "running",
			st: core.ScanStatus{
				IntranetEnabled:       true,
				IntranetRunning:       true,
				IntranetRound:         2,
				IntranetTotal:         69887,
				IntranetDone:          12000,
				IntranetAdded:         7,
				IntranetGatewayPassed: 19,
				IntranetStartedAt:     now.Add(-30 * time.Second),
				FriendScanning:        true,
			},
			want: "扫描中... (17%)",
		},
		{
			name: "running-not-premature-100",
			st: core.ScanStatus{
				IntranetEnabled: true,
				IntranetRunning: true,
				IntranetTotal:   69887,
				IntranetDone:    69886,
			},
			want: "扫描中... (99%)",
		},
		{
			name: "running-complete-100",
			st: core.ScanStatus{
				IntranetEnabled: true,
				IntranetRunning: true,
				IntranetTotal:   100,
				IntranetDone:    100,
			},
			want: "扫描中... (100%)",
		},
		{
			name: "slow-running-silent",
			st: core.ScanStatus{
				IntranetEnabled:      true,
				IntranetRound:        1,
				IntranetNextStartAt:  now.Add(25 * time.Minute),
				SlowRunning:          true,
				SlowStartedAt:        now.Add(-2 * time.Minute),
				SlowProbedIPs:        3450,
				SlowRemainingSubnets: 12,
				SlowAddedSubnets:     3,
			},
			want: "扫描完成，1500秒后开启下一轮",
		},
		{
			name: "slow-completed-silent",
			st: core.ScanStatus{
				IntranetEnabled:     true,
				IntranetRound:       1,
				IntranetNextStartAt: now.Add(25 * time.Minute),
				SlowCompleted:       true,
				SlowAddedSubnets:    4,
			},
			want: "扫描完成，1500秒后开启下一轮",
		},
		{
			name: "resting",
			st: core.ScanStatus{
				IntranetEnabled:     true,
				IntranetRound:       1,
				IntranetAdded:       5,
				IntranetNextStartAt: now.Add(29 * time.Minute),
				FriendTargetTotal:   32768,
			},
			want: "扫描完成，1740秒后开启下一轮",
		},
		{
			name: "wait-under-one-second-clamps",
			st: core.ScanStatus{
				IntranetEnabled:     true,
				IntranetNextStartAt: now.Add(200 * time.Millisecond),
			},
			want: "扫描完成，1秒后开启下一轮",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := settingsNetworkScanStatusLine(tc.st, now)
			if got != tc.want {
				t.Fatalf("status line = %q, want %q", got, tc.want)
			}
			if strings.ContainsAny(got, "\r\n") {
				t.Fatalf("status line must be single-line: %q", got)
			}
			if w := approxSmallTextWidth(got); w > settingsContentW-4 {
				t.Fatalf("status line width ~%.0fpx exceeds %dpx: %q", w, settingsContentW, got)
			}
			if strings.Contains(got, "慢扫") {
				t.Fatalf("slow sweep must stay silent in status line: %q", got)
			}
		})
	}

	if got := settingsNetworkScanStatusLine(core.ScanStatus{IntranetEnabled: true, IntranetRunning: true}, now); got != "扫描中... (0%)" {
		t.Fatalf("zero-total running status = %q, want %q", got, "扫描中... (0%)")
	}
}
