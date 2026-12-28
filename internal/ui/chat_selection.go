package ui

import (
	"time"

	"github.com/lxn/walk"

	"qingchat/internal/model"
)

// Chat text selection inside one message bubble.
//
// Interaction contract (WeChat-like selectable chat text):
//   - press and drag with the left button over a text bubble selects the rune
//     range under the pointer (dragging outside the bubble clamps to the text
//     ends); the highlight is painted behind the glyphs;
//   - a left double-click on a bubble selects all of its text;
//   - right-clicking the bubble opens the usual message menu; 复制 copies the
//     selected range when the selection belongs to that message, otherwise
//     the whole message text (so double-click + right-click + 复制 copies all);
//   - clicking anywhere else collapses the selection; a plain left click on a
//     link still opens it (on mouse-up, so dragging across links can select).

const (
	chatDoubleClickWindow = 500 * time.Millisecond
	chatDoubleClickSlop   = 4
	chatDragSlop          = 2
)

// selectedText returns the selected substring of m.Text, or "" when nothing
// (or a collapsed range) is selected in this message.
func (a *App) selectedText(m *model.ChatMessage) string {
	if a == nil || m == nil || a.selMsgID != m.ID || a.selStart >= a.selEnd {
		return ""
	}
	rs := []rune(m.Text)
	start, end := a.selStart, a.selEnd
	if start < 0 {
		start = 0
	}
	if end > len(rs) {
		end = len(rs)
	}
	if start >= end {
		return ""
	}
	return string(rs[start:end])
}

// clearTextSelection collapses any active text selection and drag state.
func (a *App) clearTextSelection() {
	if a == nil {
		return
	}
	had := a.selMsgID != "" || a.selDragging || a.selStart != a.selEnd
	a.selMsgID = ""
	a.selAnchor, a.selStart, a.selEnd = 0, 0, 0
	a.selDragging = false
	a.selDragMsgID = ""
	a.selDragLayout = nil
	a.selDragOrigin = walk.Rectangle{}
	a.selDragRunes = 0
	a.selDragMoved = false
	a.selDragLink = nil
	if had && a.chatView != nil {
		_ = a.chatView.Invalidate()
	}
}

// resetChatClickTracking forgets the pending double-click candidate.
func (a *App) resetChatClickTracking() {
	a.lastChatClickAt = time.Time{}
	a.lastChatClickMsg = ""
	a.lastChatClickX, a.lastChatClickY = 0, 0
}

func (a *App) chatTextRegionAt(lx, ly int) (chatTextRegion, bool) {
	for i := len(a.chatTextRects) - 1; i >= 0; i-- {
		r := a.chatTextRects[i]
		if pointIn(r.bubble, lx, ly) {
			return r, true
		}
	}
	return chatTextRegion{}, false
}

// onChatTextMouseDown starts a selection drag, or selects the whole text when
// the second click of a double-click lands on the same bubble.
func (a *App) onChatTextMouseDown(reg chatTextRegion, lx, ly int) {
	now := time.Now()
	if a.lastChatClickMsg == reg.msgID &&
		!a.lastChatClickAt.IsZero() &&
		now.Sub(a.lastChatClickAt) <= chatDoubleClickWindow &&
		absInt(lx-a.lastChatClickX) <= chatDoubleClickSlop &&
		absInt(ly-a.lastChatClickY) <= chatDoubleClickSlop {
		a.resetChatClickTracking()
		a.selMsgID = reg.msgID
		a.selAnchor, a.selStart, a.selEnd = 0, 0, reg.runes
		a.selDragging = false
		a.selDragMsgID = ""
		a.selDragLayout = nil
		a.selDragOrigin = walk.Rectangle{}
		a.selDragRunes = 0
		a.selDragMoved = false
		a.selDragLink = nil
		if a.selStart >= a.selEnd {
			a.selMsgID = ""
		}
		if a.chatView != nil {
			_ = a.chatView.Invalidate()
		}
		return
	}
	a.lastChatClickAt = now
	a.lastChatClickMsg = reg.msgID
	a.lastChatClickX, a.lastChatClickY = lx, ly

	off := reg.layout.pointToRune(lx-reg.rect.X, ly-reg.rect.Y, reg.runes)
	a.selMsgID = reg.msgID
	a.selAnchor = off
	a.selStart, a.selEnd = off, off
	a.selDragging = true
	a.selDragMsgID = reg.msgID
	a.selDragLayout = reg.layout
	a.selDragOrigin = reg.rect
	a.selDragRunes = reg.runes
	a.selDragStartX, a.selDragStartY = lx, ly
	a.selDragMoved = false
	a.selDragLink = nil
	// Pressing on a link keeps the pending URL: a plain click (no drag) opens
	// it on mouse-up, while dragging selects text across the link instead.
	for _, r := range a.hitRegions {
		if r.action == "open_url" && pointIn(r.rect, lx, ly) {
			rr := r
			a.selDragLink = &rr
			break
		}
	}
	if a.chatView != nil {
		_ = a.chatView.Invalidate()
	}
}

// updateTextSelectionDrag maps the pointer to the anchor message's layout and
// updates the selected rune range.
func (a *App) updateTextSelectionDrag(lx, ly int) {
	if !a.selDragging || a.selDragLayout == nil {
		return
	}
	off := a.selDragLayout.pointToRune(lx-a.selDragOrigin.X, ly-a.selDragOrigin.Y, a.selDragRunes)
	if absInt(lx-a.selDragStartX) > chatDragSlop || absInt(ly-a.selDragStartY) > chatDragSlop || off != a.selAnchor {
		a.selDragMoved = true
	}
	start, end := a.selAnchor, off
	if start > end {
		start, end = end, start
	}
	if start != a.selStart || end != a.selEnd {
		a.selStart, a.selEnd = start, end
		if a.selStart < a.selEnd {
			a.selDragLink = nil
		}
		if a.chatView != nil {
			_ = a.chatView.Invalidate()
		}
	}
}

// onChatTextMouseUp finishes a selection drag: a plain click collapses the
// selection (and opens a pending link), a drag keeps the selected range.
func (a *App) onChatTextMouseUp(lx, ly int) {
	if !a.selDragging {
		return
	}
	a.updateTextSelectionDrag(lx, ly)
	link := a.selDragLink
	dragged := a.selDragMoved
	a.selDragging = false
	a.selDragMsgID = ""
	a.selDragLayout = nil
	a.selDragOrigin = walk.Rectangle{}
	a.selDragRunes = 0
	a.selDragMoved = false
	a.selDragLink = nil
	if !dragged {
		a.selMsgID = ""
		a.selAnchor, a.selStart, a.selEnd = 0, 0, 0
		if link != nil {
			a.handleChatAction(*link)
			return
		}
	} else if a.selStart >= a.selEnd {
		a.selMsgID = ""
		a.selAnchor, a.selStart, a.selEnd = 0, 0, 0
	}
	if a.chatView != nil {
		_ = a.chatView.Invalidate()
	}
}

// syncChatSelection discards a selection whose message disappeared, was
// recalled or now belongs to another conversation.
func (a *App) syncChatSelection() {
	if a == nil || a.selMsgID == "" {
		return
	}
	m := a.msgByID[a.selMsgID]
	if m == nil || m.Recalled || a.displayPeerID(m.PeerID) != a.selectedPeer {
		a.selMsgID = ""
		a.selAnchor, a.selStart, a.selEnd = 0, 0, 0
		a.selDragging = false
		a.selDragMsgID = ""
		a.selDragLayout = nil
		a.selDragLink = nil
		return
	}
	if total := len([]rune(m.Text)); a.selStart > total || a.selEnd > total {
		a.selMsgID = ""
		a.selAnchor, a.selStart, a.selEnd = 0, 0, 0
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
