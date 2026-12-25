package ui

import (
	"fmt"
	"time"

	"github.com/lxn/walk"

	"qingchat/internal/core"
)

// paintSettingsNetworkStatus renders the single-line scan status below the
// help text on Settings → 好友与网段. It uses the same plain font/colour as the
// help line above (no highlight) at helpY+24, leaving all existing controls
// and layout untouched.
func (a *App) paintSettingsNetworkStatus(canvas *walk.Canvas, helpY int) {
	text := settingsNetworkScanStatusLine(a.svc.ScanStatus(), time.Now())
	drawText(canvas, text, a.fonts.small, colTextSub, a.rect(settingsContentX, helpY+24, settingsContentW, 20), tfLeftVC|tfEllipsis)
}

// settingsNetworkScanStatusLine formats the two user-facing scan states:
//
//	扫描中... (N%)          – the intranet sweep is running, N is its completion %
//	扫描完成，N秒后开启下一轮 – waiting for the next round (startup delay, silent
//	                         slow-sweep gap-fill, or the 30-minute rest)
//
// Slow sweep and friend range scanning stay silent in the background and are
// never surfaced here.
func settingsNetworkScanStatusLine(st core.ScanStatus, now time.Time) string {
	if !st.IntranetEnabled {
		return "自动扫描未开启"
	}
	if st.IntranetRunning {
		pct := 0
		if st.IntranetTotal > 0 {
			// Round to nearest percent so 99.5%+ shows 100%, but never show
			// 100% while any candidate is still pending.
			pct = int((int64(st.IntranetDone)*100 + int64(st.IntranetTotal)/2) / int64(st.IntranetTotal))
			if pct >= 100 && st.IntranetDone < st.IntranetTotal {
				pct = 99
			}
			if pct > 100 {
				pct = 100
			}
		}
		return fmt.Sprintf("扫描中... (%d%%)", pct)
	}
	secs := 1
	if !st.IntranetNextStartAt.IsZero() {
		if wait := st.IntranetNextStartAt.Sub(now); wait > 0 {
			secs = int(wait.Round(time.Second).Seconds())
			if secs < 1 {
				secs = 1
			}
		}
	}
	return fmt.Sprintf("扫描完成，%d秒后开启下一轮", secs)
}
