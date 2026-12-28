package ui

import (
	"strings"
	"unicode/utf8"

	"github.com/lxn/walk"

	"qingchat/internal/core"
	"qingchat/internal/model"
)

const (
	chatHeaderH   = 62
	chatAvatarSz  = 34
	chatSidePad   = 24
	chatGap       = 12
	chatTextInset = 14
	fileCardH     = 98

	glyphUndo = "\uE7A7" // Segoe MDL2 Assets: Undo
	glyphCopy = "\uE8C8" // Segoe MDL2 Assets: Copy
)

type chatHitRegion struct {
	rect   walk.Rectangle
	msgID  string
	action string
	url    string // target of an open_url hit region (link inside a text bubble)
}

// chatMsgRegion records the visible painted bounds of a message (text bubble
// or file card) in chatView logical coordinates so right-click hit-testing can
// offer actions such as recall.
type chatMsgRegion struct {
	rect  walk.Rectangle
	msgID string
}

// chatTextRegion records one painted text message bubble: the bubble rectangle
// (click target), the text layout origin and its per-rune layout, so mouse
// selection can map points to runes and paint highlights.
type chatTextRegion struct {
	msgID  string
	bubble walk.Rectangle
	rect   walk.Rectangle
	layout *richTextLayout
	runes  int
}

type chatLayoutItem struct {
	kind     string // time, text, file
	top      int
	height   int
	timeText string
	msg      *model.ChatMessage
	isOut    bool
	avatarX  int
	avatarY  int
	bubble   walk.Rectangle
	textRect walk.Rectangle
	card     walk.Rectangle
	status   fileStatusUI
	image    *shotThumbPreview
	rich     *richTextLayout // non-nil when the bubble uses link/emoji runs
}

func (a *App) chatOnline(peerID string) bool {
	if p, ok := a.peerByID[peerID]; ok {
		return p.Online
	}
	if p, ok := a.rawPeerByID[peerID]; ok {
		return p.Online
	}
	return false
}

func (a *App) buildChatLayout(canvas *walk.Canvas, width int, msgs []*model.ChatMessage) ([]chatLayoutItem, int) {
	items := make([]chatLayoutItem, 0, len(msgs)+8)
	if width <= 0 || len(msgs) == 0 {
		return items, 0
	}
	a.pruneChatLayoutCache(msgs)
	maxBubbleW := width * 62 / 100
	if maxBubbleW > 460 {
		maxBubbleW = 460
	}
	if avail := width - 140; maxBubbleW > avail {
		maxBubbleW = avail
	}
	if maxBubbleW < 180 {
		maxBubbleW = 180
	}
	cardW := 320
	if cardW > width-140 {
		cardW = width - 140
	}
	if cardW < 220 {
		cardW = 220
	}
	leftBubble := chatSidePad + chatAvatarSz + chatGap // 70
	rightBubble := width - leftBubble

	cursor := 0
	prevTS := int64(0)
	for i, m := range msgs {
		if i == 0 || m.Timestamp-prevTS > 5*60*1000 {
			items = append(items, chatLayoutItem{kind: "time", top: cursor, height: 30, timeText: formatChatTime(m.Timestamp)})
			cursor += 30
		}
		if m.Timestamp > prevTS {
			prevTS = m.Timestamp
		}
		isOut := m.Direction == model.DirectionOut
		top := cursor + 5
		if m.Recalled {
			// WeChat-style centred system notice in place of the withdrawn
			// content. No avatar, bubble, card or hit region is drawn.
			next := top + 26 + 8
			items = append(items, chatLayoutItem{
				kind: "recalled", msg: m, isOut: isOut, top: top, height: next - top,
			})
			cursor = next
			continue
		}
		avatarX := chatSidePad
		if isOut {
			avatarX = width - chatSidePad - chatAvatarSz
		}
		if m.Kind == model.KindFile && m.File != nil {
			imgPrev := a.shotImagePreviewFor(m, cardW)
			cw, ch := cardW, fileCardH
			if imgPrev != nil {
				cw, ch = imgPrev.cardW, imgPrev.cardH
			}
			cardX := leftBubble
			if isOut {
				cardX = rightBubble - cw
			}
			next := top + ch + 10
			items = append(items, chatLayoutItem{
				kind: "file", msg: m, isOut: isOut, top: top, height: next - top,
				avatarX: avatarX, avatarY: top + 1,
				card:   a.rect(cardX, top, cw, ch),
				status: a.fileStatus(m),
				image:  imgPrev,
			})
			cursor = next
			continue
		}
		// Text bubble measurement uses the shared glyph layout (selection,
		// links and emoji all share one geometry), cached per message/width.
		natural, naturalW := a.chatTextLayout(canvas, m)
		natW := naturalW
		if natW < 1 {
			natW = 14
		}
		bubbleW := natW + chatTextInset*2
		if bubbleW > maxBubbleW {
			bubbleW = maxBubbleW
		}
		if bubbleW < 46 {
			bubbleW = 46
		}
		textW := bubbleW - chatTextInset*2
		rich := a.chatWrappedLayout(canvas, m, natural, naturalW, textW)
		textH := rich.height
		if textH < 16 {
			textH = 16
		}
		bubbleH := textH + 20
		if bubbleH < 38 {
			bubbleH = 38
		}
		statusExtra := 0
		if isOut {
			statusExtra = 18
		}
		bubbleX := leftBubble
		if isOut {
			bubbleX = rightBubble - bubbleW
		}
		next := top + bubbleH + statusExtra + 10
		items = append(items, chatLayoutItem{
			kind: "text", msg: m, isOut: isOut, top: top, height: next - top,
			avatarX: avatarX, avatarY: top + 1,
			bubble:   a.rect(bubbleX, top, bubbleW, bubbleH),
			textRect: a.rect(bubbleX+chatTextInset, top+10, textW, textH),
			rich:     rich,
		})
		cursor = next
	}
	return items, cursor + 10
}

func (a *App) paintChatView(canvas *walk.Canvas, update walk.Rectangle) error {
	b := a.chatView.ClientBounds()
	w, h := b.Width, b.Height
	if w <= 0 || h <= 0 {
		return nil
	}
	_ = canvas.FillRectangle(a.brush(colCanvas), b)
	a.hitRegions = a.hitRegions[:0]
	a.chatMsgRects = a.chatMsgRects[:0]
	a.chatTextRects = a.chatTextRects[:0]
	if a.railTab == "contacts" {
		// 通讯录 replaces the conversation with the contact profile card.
		a.chatContentH, a.chatViewportH = 0, 0
		a.paintContactPane(canvas, w, h)
		return nil
	}
	if a.selectedPeer == "" {
		// No conversation selected: the composer is hidden and the placeholder
		// fills the right pane, so there is no composer divider to draw.
		a.chatContentH, a.chatViewportH = 0, 0
		a.paintNoConversation(canvas, w, h)
		return nil
	}
	peer, ok := a.peerByID[a.selectedPeer]
	if !ok {
		a.chatContentH, a.chatViewportH = 0, 0
		a.paintNoConversation(canvas, w, h)
		return nil
	}
	msgs := a.messagesByPeer[a.selectedPeer]
	items, totalH := a.buildChatLayout(canvas, w, msgs)
	viewportH := h - chatHeaderH
	if viewportH < 0 {
		viewportH = 0
	}
	maxScroll := totalH - viewportH
	if maxScroll < 0 {
		maxScroll = 0
	}
	if a.chatStick {
		a.chatScrollTop = maxScroll
	}
	if a.chatScrollTop < 0 {
		a.chatScrollTop = 0
	}
	if a.chatScrollTop > maxScroll {
		a.chatScrollTop = maxScroll
	}
	a.chatContentH = totalH
	a.chatViewportH = viewportH
	offset := chatHeaderH - a.chatScrollTop

	if len(msgs) == 0 {
		a.paintEmptyConversation(canvas, peer, w, h)
	} else {
		for _, it := range items {
			top := it.top + offset
			bottom := top + it.height
			if bottom < chatHeaderH || top > h {
				continue
			}
			switch it.kind {
			case "time":
				if top+24 >= chatHeaderH && top <= h {
					drawText(canvas, it.timeText, a.fonts.tiny, colTextMute, a.rect(0, top, w, 24), tfCenter)
				}
			case "text":
				if r := it.bubble; r.Width > 0 && it.msg != nil {
					r.Y += offset
					a.chatMsgRects = append(a.chatMsgRects, chatMsgRegion{rect: r, msgID: it.msg.ID})
				}
				a.paintTextItem(canvas, it, offset, w)
			case "file":
				if r := it.card; r.Width > 0 && it.msg != nil {
					r.Y += offset
					a.chatMsgRects = append(a.chatMsgRects, chatMsgRegion{rect: r, msgID: it.msg.ID})
				}
				a.paintFileItem(canvas, it, offset, w, h)
			case "recalled":
				if top+26 >= chatHeaderH && top <= h && it.msg != nil {
					notice := "对方撤回了一条消息"
					if it.isOut {
						notice = "你撤回了一条消息"
					}
					drawText(canvas, notice, a.fonts.small, colTextMute, a.rect(0, top, w, 26), tfCenter)
				}
			}
		}
		// Subtle scroll indicator on the far right of the message viewport.
		if totalH > viewportH && viewportH > 24 && maxScroll > 0 {
			trackY := chatHeaderH + 10
			trackH := viewportH - 20
			thumbH := trackH * viewportH / totalH
			if thumbH < 28 {
				thumbH = 28
			}
			if thumbH > trackH {
				thumbH = trackH
			}
			thumbY := trackY
			if trackH > thumbH {
				thumbY = trackY + (trackH-thumbH)*a.chatScrollTop/maxScroll
			}
			fillRound(canvas, a.brush(colThumb), w-6, thumbY, 3, thumbH, 2)
		}
	}
	// If the pointer left every clickable card, drop the stale hover.
	if a.hoverFileMsg != "" {
		stillThere := false
		for _, r := range a.hitRegions {
			if r.msgID == a.hoverFileMsg {
				stillThere = true
				break
			}
		}
		if !stillThere {
			a.hoverFileMsg = ""
		}
	}
	a.paintChatHeader(canvas, peer, w)
	if a.chatMenu != nil {
		a.paintChatMenu(canvas)
	}
	if a.emojiOpen {
		a.paintEmojiPicker(canvas)
	}
	return nil
}

// chatMenuItem is one row in the painted message context menu.
type chatMenuItem struct {
	id    string // "recall" or "delete"
	label string
	icon  string
	rect  walk.Rectangle
}

// chatMenuState is the painted right-click menu for one chat message and its
// currently available actions.
type chatMenuState struct {
	msgID string
	rect  walk.Rectangle
	items []chatMenuItem
	hover int // hovered item index, -1 for none
	key   string
}

// paintChatMenu draws the message context menu (撤回 / 删除) with the active
// theme tokens and the same rounded hairline language as the dialogs.
func (a *App) paintChatMenu(canvas *walk.Canvas) {
	menu := a.chatMenu
	if menu == nil || menu.rect.Width <= 0 || menu.rect.Height <= 0 {
		return
	}
	r := menu.rect
	fillRoundBorder(canvas, a.brush(colDivider), a.brush(colPane), r.X, r.Y, r.Width, r.Height, 8)
	for i, it := range menu.items {
		if i > 0 {
			fillRect(canvas, a.brush(colHairline), r.X+8, it.rect.Y, r.Width-16, 1)
		}
		labelColor, iconColor := colText, colAccentText
		if it.id == "delete" {
			labelColor, iconColor = colDanger, colDanger
		}
		if i == menu.hover {
			fillRound(canvas, a.brush(colAccentSoft), it.rect.X, it.rect.Y, it.rect.Width, it.rect.Height, 7)
			if it.id != "delete" {
				labelColor = colTitle
			}
		}
		drawText(canvas, it.icon, a.fonts.icon, iconColor, a.rect(it.rect.X+10, it.rect.Y, 18, it.rect.Height), tfCenter)
		drawText(canvas, it.label, a.fonts.small, labelColor, a.rect(it.rect.X+34, it.rect.Y, it.rect.Width-42, it.rect.Height), tfLeftVC)
	}
}

func (a *App) paintTextItem(canvas *walk.Canvas, it chatLayoutItem, offset, width int) {
	m := it.msg
	if m == nil {
		return
	}
	avatarName := a.peerName(m.PeerID)
	if it.isOut {
		avatarName = a.self.Name
	}
	a.drawAvatar(canvas, it.avatarX, it.avatarY+offset, chatAvatarSz, avatarName, a.brush(colCanvas), 0)

	br := a.brush(colBubbleIn)
	if it.isOut {
		br = a.brush(colBubbleOut)
	}
	bubble := it.bubble
	bubble.Y += offset
	fillRound(canvas, br, bubble.X, bubble.Y, bubble.Width, bubble.Height, 12)
	tr := it.textRect
	tr.Y += offset
	if it.rich != nil {
		a.chatTextRects = append(a.chatTextRects, chatTextRegion{
			msgID:  m.ID,
			bubble: bubble,
			rect:   tr,
			layout: it.rich,
			runes:  utf8.RuneCountInString(m.Text),
		})
		if a.selMsgID == m.ID && a.selStart < a.selEnd {
			for _, r := range it.rich.selectionRects(a.selStart, a.selEnd) {
				fillRect(canvas, a.brush(colTextSel), tr.X+r.X, tr.Y+r.Y, r.Width, r.Height)
			}
		}
		a.paintRichText(canvas, it.rich, tr.X, tr.Y, m.ID)
	} else {
		drawText(canvas, m.Text, a.fonts.body, colText, tr, tfWrap)
	}
	if it.isOut {
		status, color := a.textDeliveryStatus(m)
		r := outgoingStatusRect(bubble, textWidth(canvas, status, a.fonts.tiny), width)
		drawText(canvas, status, a.fonts.tiny, color, r, tfRightVC)
	}
}

// outgoingStatusRect right-aligns an outgoing message's delivery status with
// the bubble's right edge. Short bubbles (for example a single character) are
// narrower than strings like "对方离线，上线后送达"; the status rect expands to
// the left so the whole text stays visible instead of being clipped to the
// bubble width.
func outgoingStatusRect(bubble walk.Rectangle, statusWidth, viewWidth int) walk.Rectangle {
	right := bubble.X + bubble.Width
	width := bubble.Width
	if statusWidth > 0 {
		if need := statusWidth + 16; need > width {
			width = need
		}
	}
	// The status is right-aligned, so extra width on the left is empty and
	// invisible. Keep a generous floor so short bubbles can never clip the
	// offline notice even when text measurement underestimates at some DPIs.
	const minStatusWidth = 200
	if width < minStatusWidth {
		width = minStatusWidth
	}
	const leftBoundary = chatSidePad + chatAvatarSz + chatGap
	if viewWidth > 0 {
		if limit := viewWidth - chatSidePad; right > limit {
			right = limit
		}
	}
	if avail := right - leftBoundary; avail > 0 && width > avail {
		width = avail
	}
	if width < 1 {
		width = 1
	}
	return walk.Rectangle{X: right - width, Y: bubble.Y + bubble.Height + 3, Width: width, Height: 15}
}

func (a *App) textDeliveryStatus(m *model.ChatMessage) (string, walk.Color) {
	switch m.Status {
	case model.TextPending:
		if a.protocolPeerOnline(m.PeerID) {
			return "发送中…", colTextMute
		}
		return "对方离线，上线后送达", colTextMute
	case model.TextDelivered:
		return "已送达", colTextMute
	case model.TextRead:
		return "已读", colAccentText
	case model.TextFailed:
		return "发送失败", colDanger
	}
	return "待送达", colTextMute
}

func (a *App) paintFileItem(canvas *walk.Canvas, it chatLayoutItem, offset, width, height int) {
	m := it.msg
	if m == nil || m.File == nil {
		return
	}
	avatarName := a.peerName(m.PeerID)
	if it.isOut {
		avatarName = a.self.Name
	}
	a.drawAvatar(canvas, it.avatarX, it.avatarY+offset, chatAvatarSz, avatarName, a.brush(colCanvas), 0)

	card := it.card
	card.Y += offset
	hover := it.status.Clickable && a.hoverFileMsg == m.ID

	// Card surface. Outgoing cards share the outgoing bubble tint, incoming
	// cards sit on a white plate with a hairline. Hover deepens the line.
	borderColor := colCardBorder
	if it.isOut {
		borderColor = colCardBorderOut
	}
	if hover {
		borderColor = colAccentWave
	}
	border := a.brush(borderColor)
	fillColor := colCanvas
	if it.isOut {
		fillColor = colBubbleOut
	}
	fill := a.brush(fillColor)
	fillRoundBorder(canvas, border, fill, card.X, card.Y, card.Width, card.Height, 13)

	var linkRect walk.Rectangle
	if it.image != nil {
		linkRect = a.paintImageFileContent(canvas, it, card, fillColor, borderColor)
	} else {
		linkRect = a.paintPlainFileContent(canvas, it, card)
	}
	st := it.status
	if st.Clickable {
		// Register the card (and its folder link) whenever any part of it is
		// visible in the message viewport; clicks above the header are already
		// rejected by onChatMouseDown, so a partially scrolled card still
		// opens on the visible part.
		if card.Y+card.Height > chatHeaderH && card.Y < height {
			a.hitRegions = append(a.hitRegions, chatHitRegion{rect: card, msgID: m.ID, action: st.Action})
			if st.LinkText != "" && linkRect.Width > 0 {
				// Appended after the whole-card region so the reverse click scan
				// picks the folder link first inside its own bounds.
				a.hitRegions = append(a.hitRegions, chatHitRegion{rect: linkRect, msgID: m.ID, action: st.LinkAction})
			}
		}
	}
}

func (a *App) paintPlainFileContent(canvas *walk.Canvas, it chatLayoutItem, card walk.Rectangle) walk.Rectangle {
	m := it.msg
	if m == nil || m.File == nil {
		return walk.Rectangle{}
	}
	// File glyph tile.
	tileBrush := a.brush(colFileTile)
	if it.isOut {
		tileBrush = a.brush(colCanvas)
	}
	fillRound(canvas, tileBrush, card.X+14, card.Y+14, 40, 40, 10)
	drawText(canvas, glyphDocument, a.fonts.iconLg, colAccentText, a.rect(card.X+14, card.Y+14, 40, 40), tfCenter)

	textX := card.X + 66
	textW := card.Width - 66 - 16
	drawText(canvas, m.File.Name, a.fonts.bodyBold, colTitle, a.rect(textX, card.Y+12, textW, 20), tfEllipsis)

	meta := formatBytes(m.File.Size) + " · 来自 " + a.peerName(m.PeerID)
	if it.isOut {
		meta = formatBytes(m.File.Size) + " · 我发送的文件"
	}
	drawText(canvas, meta, a.fonts.small, colTextMute, a.rect(textX, card.Y+32, textW, 19), tfEllipsis)

	st := it.status
	statusRect := a.rect(card.X+16, card.Y+60, card.Width-16-16-18, 19)
	linkRect := a.drawFileStatusLine(canvas, st, card, statusRect)
	if st.ShowProgress {
		barX, barY, barW, barH := card.X+16, card.Y+82, card.Width-32, 3
		track := a.brush(colTrackIn)
		if it.isOut {
			track = a.brush(colTrackOut)
		}
		fillRound(canvas, track, barX, barY, barW, barH, 2)
		innerW := int(float64(barW) * st.Progress)
		if innerW < 2 && st.Progress > 0 {
			innerW = 2
		}
		if innerW > barW {
			innerW = barW
		}
		barBrush := a.brush(colAccent)
		if st.Color == colWarning {
			barBrush = a.brush(colWarning)
		}
		if innerW > 0 {
			fillRound(canvas, barBrush, barX, barY, innerW, barH, 2)
		}
	}
	return linkRect
}

// paintImageFileContent draws the inline preview and footer for a completed
// image file. Geometry comes from the same shotImagePreviewFor call the layout
// used, so scrolling, hit regions and file actions stay exact.
func (a *App) paintImageFileContent(canvas *walk.Canvas, it chatLayoutItem, card walk.Rectangle, fill, border walk.Color) walk.Rectangle {
	m := it.msg
	if m == nil || m.File == nil || it.image == nil {
		return walk.Rectangle{}
	}
	_ = a.paintShotImageTile(canvas, it.image, card, fill, border, canvas.DPI())

	textX := card.X + 16
	textW := card.Width - 32
	textTop := card.Y + shotPreviewPad + it.image.imgH + 10
	drawText(canvas, m.File.Name, a.fonts.bodyBold, colTitle, a.rect(textX, textTop, textW, 20), tfEllipsis)

	meta := formatBytes(m.File.Size) + " · 来自 " + a.peerName(m.PeerID)
	if it.isOut {
		meta = formatBytes(m.File.Size) + " · 我发送的文件"
	}
	drawText(canvas, meta, a.fonts.small, colTextMute, a.rect(textX, textTop+22, textW, 18), tfEllipsis)

	st := it.status
	statusY := textTop + 45
	statusRect := a.rect(textX, statusY, textW, 20)
	return a.drawFileStatusLine(canvas, st, card, statusRect)
}

// drawFileStatusLine paints one card status row and returns the clickable
// rect of its inline blue link (zero when the status has no link). On a
// completed file the row reads "已接收 · 点击打开文件位置" with only the
// trailing link opening the containing folder; the rest of the card opens
// the file itself.
func (a *App) drawFileStatusLine(canvas *walk.Canvas, st fileStatusUI, card walk.Rectangle, statusRect walk.Rectangle) walk.Rectangle {
	if st.LinkText == "" {
		drawText(canvas, st.Text, a.fonts.small, st.Color, statusRect, tfEllipsis)
		if st.Clickable {
			a.drawChevron(canvas, st.Color, a.rect(card.X+card.Width-16-12, statusRect.Y, 12, statusRect.Height))
		}
		return walk.Rectangle{}
	}
	prefix := st.Text + " · "
	prefixW := textWidth(canvas, prefix, a.fonts.small)
	drawText(canvas, prefix, a.fonts.small, st.Color, a.rect(statusRect.X, statusRect.Y, statusRect.Width, statusRect.Height), tfEllipsis)
	linkX := statusRect.X + prefixW
	if linkX > statusRect.X+statusRect.Width-20 {
		linkX = statusRect.X + statusRect.Width - 20
	}
	linkRect := a.rect(linkX, statusRect.Y, statusRect.X+statusRect.Width-linkX, statusRect.Height)
	drawText(canvas, st.LinkText, a.fonts.small, colAccentText, linkRect, tfEllipsis)
	linkW := textWidth(canvas, st.LinkText, a.fonts.small)
	if max := linkRect.Width - 14; linkW > max {
		linkW = max
	}
	if linkW < 1 {
		linkW = 1
	}
	chevron := a.rect(linkRect.X+linkW+2, statusRect.Y, 12, statusRect.Height)
	a.drawChevron(canvas, colAccentText, chevron)
	// Both the blue label and its chevron are the folder link; empty space to
	// the right still belongs to the whole-card open-file action.
	hitW := linkW + 2 + 12
	if hitW > linkRect.Width {
		hitW = linkRect.Width
	}
	return a.rect(linkRect.X, linkRect.Y, hitW, linkRect.Height)
}

func (a *App) paintChatHeader(canvas *walk.Canvas, peer core.PeerView, width int) {
	// Opaque header painted last so scrolled bubbles never show through.
	_ = canvas.FillRectangle(a.brush(colCanvas), a.rect(0, 0, width, chatHeaderH))
	fillRect(canvas, a.brush(colHairline), 0, chatHeaderH-1, width, 1)

	if badge := a.peerBadge(peer.ID); badge != "" {
		badgeW := a.peerBadgeWidth(canvas, badge)
		avail := width - 52 - badgeW - 8
		if avail < 24 {
			avail = 24
		}
		// Measure in the actual heading font: a short Chinese name must keep
		// both characters instead of being ellipsized by the narrower list font.
		drawW := textWidth(canvas, peer.Name, a.fonts.heading)
		if drawW > avail {
			drawW = avail
		}
		drawText(canvas, peer.Name, a.fonts.heading, colTitle, a.rect(26, 9, drawW, 26), tfEllipsis)
		badgeX := 26 + drawW + 8
		if badgeX+badgeW > width-26 {
			badgeX = width - 26 - badgeW
		}
		a.paintPeerBadge(canvas, badge, badgeX, 13)
	} else {
		drawText(canvas, peer.Name, a.fonts.heading, colTitle, a.rect(26, 9, width-52, 26), tfEllipsis)
	}
	status := "离线"
	dotBrush := a.brush(colOffline)
	if peer.Online {
		status = "在线"
		dotBrush = a.brush(colOnline)
	}
	fillEllipse(canvas, dotBrush, 27, 44, 7, 7)
	drawText(canvas, status, a.fonts.small, colTextSub, a.rect(40, 36, width-66, 20), tfLeftVC)
}

// paintNoConversation is the empty 消息 pane shown before a peer is selected:
// one large, faint XChat mark centred on the full right pane, matching the
// contact book placeholder and WeChat's empty chat pane.
func (a *App) paintNoConversation(canvas *walk.Canvas, w, h int) {
	a.paintPaneLogoPlaceholder(canvas, w, h)
}

// chatEmptyLayout computes the no-messages placeholder geometry: a 52px
// avatar followed by the title and hint rows, vertically centred in the
// viewport below the chat header. The 12px avatar-to-title gap matches the
// conversation-list empty state; title and hint keep their original spacing.
func chatEmptyLayout(w, h int) (avatar, title, hint walk.Rectangle) {
	const (
		avatarSize = 52
		gap        = 12
		titleH     = 24
		titleHint  = 26
		hintH      = 20
	)
	blockH := avatarSize + gap + titleH + (titleHint - titleH) + hintH
	avY := chatHeaderH + (h-chatHeaderH-blockH)/2
	if avY < chatHeaderH+16 {
		avY = chatHeaderH + 16
	}
	avatar = walk.Rectangle{X: w/2 - avatarSize/2, Y: avY, Width: avatarSize, Height: avatarSize}
	title = walk.Rectangle{X: 0, Y: avY + avatarSize + gap, Width: w, Height: titleH}
	hint = walk.Rectangle{X: 24, Y: title.Y + titleHint, Width: w - 48, Height: hintH}
	return
}

func (a *App) paintEmptyConversation(canvas *walk.Canvas, peer core.PeerView, w, h int) {
	avatar, title, hintRect := chatEmptyLayout(w, h)
	a.drawAvatar(canvas, avatar.X, avatar.Y, avatar.Width, peer.Name, a.brush(colCanvas), 0)
	drawText(canvas, "还没有消息", a.fonts.bodyBold, colTitle, title, tfCenter)
	hint := "发一条消息，开始和 " + peer.Name + " 的对话"
	if !peer.Online {
		hint = "对方当前离线，消息会在上线后自动送达"
	}
	drawText(canvas, hint, a.fonts.small, colTextMute, hintRect, tfCenter)
}

func (a *App) onChatMouseMove(x, y int, button walk.MouseButton) {
	if a.avatarMenuOpen {
		a.chatView.SetCursor(walk.CursorArrow())
		return
	}
	lx, ly := toLogical(a.chatView, x, y)
	if a.selDragging {
		// Drag-selecting text: walk holds mouse capture from the left button
		// down, so moves keep arriving even outside the bubble.
		if button&walk.LeftButton != 0 {
			a.updateTextSelectionDrag(lx, ly)
		}
		a.chatView.SetCursor(walk.CursorIBeam())
		return
	}
	if a.emojiOpen {
		hover := a.emojiCellAt(lx, ly)
		if hover != a.emojiHover {
			a.emojiHover = hover
			_ = a.chatView.Invalidate()
		}
		if hover >= 0 {
			a.chatView.SetCursor(walk.CursorHand())
		} else {
			a.chatView.SetCursor(walk.CursorArrow())
		}
		return
	}
	if a.railTab == "contacts" {
		hover := a.contactProfileActionRect.Width > 0 && pointIn(a.contactProfileActionRect, lx, ly)
		if hover != a.contactProfileActionHover {
			a.contactProfileActionHover = hover
			_ = a.chatView.Invalidate()
		}
		if hover {
			a.chatView.SetCursor(walk.CursorHand())
		} else {
			a.chatView.SetCursor(walk.CursorArrow())
		}
		return
	}
	if a.chatMenu != nil {
		hover := -1
		for i := range a.chatMenu.items {
			if pointIn(a.chatMenu.items[i].rect, lx, ly) {
				hover = i
				break
			}
		}
		if hover != a.chatMenu.hover {
			a.chatMenu.hover = hover
			_ = a.chatView.Invalidate()
		}
		if hover >= 0 {
			a.chatView.SetCursor(walk.CursorHand())
		} else {
			a.chatView.SetCursor(walk.CursorArrow())
		}
		return
	}
	hoverID := ""
	if ly >= chatHeaderH {
		for _, r := range a.hitRegions {
			if pointIn(r.rect, lx, ly) {
				hoverID = r.msgID
				break
			}
		}
	}
	if hoverID != a.hoverFileMsg {
		a.hoverFileMsg = hoverID
		_ = a.chatView.Invalidate()
	}
	if hoverID != "" {
		a.chatView.SetCursor(walk.CursorHand())
	} else if ly >= chatHeaderH {
		if _, ok := a.chatTextRegionAt(lx, ly); ok {
			a.chatView.SetCursor(walk.CursorIBeam())
		} else {
			a.chatView.SetCursor(walk.CursorArrow())
		}
	} else {
		a.chatView.SetCursor(walk.CursorArrow())
	}
}

func (a *App) onChatMouseUp(x, y int, button walk.MouseButton) {
	if button != walk.LeftButton || !a.selDragging {
		return
	}
	lx, ly := toLogical(a.chatView, x, y)
	a.onChatTextMouseUp(lx, ly)
}

func (a *App) onChatMouseDown(x, y int, button walk.MouseButton) {
	if a.convMenuOpen {
		// The first click outside the conversation-row menu only dismisses it.
		a.closeConvRowMenu()
		return
	}
	if a.avatarMenuOpen {
		// The first click outside a floating menu only dismisses it.
		a.closeAvatarMenu()
		return
	}
	lx, ly := toLogical(a.chatView, x, y)
	if a.emojiOpen {
		if button == walk.LeftButton {
			if idx := a.emojiCellAt(lx, ly); idx >= 0 {
				a.insertInputText(emojiPalette[idx])
				return
			}
		}
		a.closeEmojiPicker()
		if button == walk.LeftButton {
			// A click outside only dismisses the picker; it must not also
			// trigger a card or link underneath.
			return
		}
	}
	if a.railTab == "contacts" {
		if button == walk.LeftButton && a.contactProfileActionRect.Width > 0 && pointIn(a.contactProfileActionRect, lx, ly) {
			if peer, ok := a.peerByID[a.contactSelected]; ok {
				a.openChatFromContact(peer.ID)
			}
		}
		return
	}
	if button == walk.RightButton {
		a.openChatMenuAt(lx, ly)
		return
	}
	if button != walk.LeftButton {
		return
	}
	if a.chatMenu != nil {
		idx := -1
		for i := range a.chatMenu.items {
			if pointIn(a.chatMenu.items[i].rect, lx, ly) {
				idx = i
				break
			}
		}
		if idx >= 0 {
			msgID := a.chatMenu.msgID
			action := a.chatMenu.items[idx].id
			a.closeChatMenu()
			a.performChatMenuAction(msgID, action)
		} else {
			// A click outside the menu only dismisses it; do not also trigger
			// a card action underneath.
			a.closeChatMenu()
		}
		return
	}
	if ly < chatHeaderH {
		a.clearTextSelection()
		return
	}
	if reg, ok := a.chatTextRegionAt(lx, ly); ok {
		// Text bubbles handle the left button themselves: drag selects a
		// rune range, a plain click on a link opens it on release.
		a.onChatTextMouseDown(reg, lx, ly)
		return
	}
	// Any other left click collapses an existing text selection.
	a.clearTextSelection()
	for i := len(a.hitRegions) - 1; i >= 0; i-- {
		r := a.hitRegions[i]
		if pointIn(r.rect, lx, ly) {
			a.handleChatAction(r)
			return
		}
	}
}

// chatMenuItems builds the actions available for msgID: 复制 for any text
// message of either direction, 撤回 for an outgoing message queued to an
// offline peer or delivered while the peer is online, and 删除 for the local
// record of a successfully sent message. FeiQ text messages only offer 复制
// because the IPMsg channel has no recall or local-delete contract.
func (a *App) chatMenuItems(msgID string) ([]chatMenuItem, string) {
	if a == nil || msgID == "" {
		return nil, ""
	}
	m := a.msgByID[msgID]
	if m == nil || m.Recalled {
		return nil, ""
	}
	var items []chatMenuItem
	var key string
	if m.Kind == model.KindText && strings.TrimSpace(m.Text) != "" {
		items = append(items, chatMenuItem{id: "copy", label: "复制", icon: glyphCopy})
		key += "c"
	}
	if !a.isFeiqMessage(msgID) && a.svc != nil {
		if a.svc.CanUnsend(msgID) {
			items = append(items, chatMenuItem{id: "recall", label: "撤回", icon: glyphUndo})
			key += "u"
		} else if a.svc.CanRecall(msgID) {
			items = append(items, chatMenuItem{id: "recall", label: "撤回", icon: glyphUndo})
			key += "r"
		}
		if a.svc.CanDeleteSent(msgID) {
			items = append(items, chatMenuItem{id: "delete", label: "删除", icon: glyphDelete})
			key += "d"
		}
	}
	return items, key
}

// openChatMenuAt opens the painted message context menu when the pointer is
// over a message that has at least one valid action. Right-clicking anything
// else simply dismisses the menu.
func (a *App) openChatMenuAt(lx, ly int) {
	a.closeAvatarMenu()
	a.closeEmojiPicker()
	if ly < chatHeaderH || a.selectedPeer == "" {
		a.closeChatMenu()
		return
	}
	msgID := ""
	for i := len(a.chatMsgRects) - 1; i >= 0; i-- {
		if pointIn(a.chatMsgRects[i].rect, lx, ly) {
			msgID = a.chatMsgRects[i].msgID
			break
		}
	}
	if msgID == "" {
		a.closeChatMenu()
		return
	}
	// Right-clicking another message discards a selection that belongs to a
	// different bubble; the copy action only uses a selection of its own
	// message.
	if a.selMsgID != "" && a.selMsgID != msgID {
		a.clearTextSelection()
	}
	items, key := a.chatMenuItems(msgID)
	if len(items) == 0 {
		a.closeChatMenu()
		return
	}
	const menuW, itemH, pad = 112, 34, 2
	menuH := len(items)*itemH + pad*2
	b := a.chatView.ClientBounds()
	mx, my := lx+6, ly+2
	if mx+menuW > b.Width-10 {
		mx = lx - menuW - 6
	}
	if my+menuH > b.Height-10 {
		my = ly - menuH - 4
	}
	if mx < 10 {
		mx = 10
	}
	if my < chatHeaderH+6 {
		my = chatHeaderH + 6
	}
	if my+menuH > b.Height-10 {
		my = b.Height - 10 - menuH
	}
	for i := range items {
		items[i].rect = a.rect(mx+pad, my+pad+i*itemH, menuW-2*pad, itemH)
	}
	a.chatMenu = &chatMenuState{msgID: msgID, rect: a.rect(mx, my, menuW, menuH), items: items, hover: -1, key: key}
	a.hoverFileMsg = ""
	_ = a.chatView.Invalidate()
}

func (a *App) closeChatMenu() {
	if a.chatMenu == nil {
		return
	}
	a.chatMenu = nil
	if a.chatView != nil {
		_ = a.chatView.Invalidate()
	}
}

// closeRecallMenu keeps the historical helper name used across the window
// plumbing; it now closes the generalized message context menu.
func (a *App) closeRecallMenu() {
	a.closeChatMenu()
}

// performChatMenuAction runs the chosen context action. 复制 copies the
// message text to the clipboard — only the selected rune range when this
// message has an active text selection, otherwise the whole message; 撤回
// withdraws an offline-queued message locally (so it is never sent) or asks
// the online peer to recall a delivered one; 删除 removes only the local
// history record and never touches files on disk.
func (a *App) performChatMenuAction(msgID, action string) {
	if msgID == "" || a.svc == nil {
		return
	}
	switch action {
	case "copy":
		if m := a.msgByID[msgID]; m != nil {
			text := m.Text
			if a.selMsgID == msgID {
				if selected := a.selectedText(m); selected != "" {
					text = selected
				}
			}
			if err := walk.Clipboard().SetText(text); err != nil {
				walk.MsgBox(a.mw, "复制失败", "无法写入剪贴板，请稍后重试。", walk.MsgBoxOK|walk.MsgBoxIconWarning)
			}
		}
	case "recall":
		var err error
		if a.svc.CanUnsend(msgID) {
			err = a.svc.UnsendMessage(msgID)
		} else {
			err = a.svc.RecallMessage(msgID)
		}
		if err != nil {
			walk.MsgBox(a.mw, "无法撤回", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		}
	case "delete":
		if err := a.svc.DeleteSentMessage(msgID); err != nil {
			walk.MsgBox(a.mw, "无法删除", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		}
	}
	a.refreshData(false)
	a.invalidateAll()
}

func fileMessagePath(m *model.ChatMessage) string {
	if m == nil || m.File == nil {
		return ""
	}
	if m.Direction == model.DirectionIn {
		return m.File.SavedPath
	}
	return m.File.SourcePath
}

func (a *App) handleChatAction(r chatHitRegion) {
	m := a.msgByID[r.msgID]
	if m == nil {
		return
	}
	if r.action == "open_url" {
		if err := core.OpenURL(normalizeWebURL(r.url)); err != nil {
			walk.MsgBox(a.mw, "打开链接", "无法打开链接：\r\n"+r.url, walk.MsgBoxOK|walk.MsgBoxIconWarning)
		}
		return
	}
	if m.File == nil {
		return
	}
	switch r.action {
	case "open_file":
		path := fileMessagePath(m)
		if path == "" {
			return
		}
		if err := core.OpenFile(path); err != nil {
			walk.MsgBox(a.mw, "打开文件", "文件不存在或已被移动：\r\n"+path, walk.MsgBoxOK|walk.MsgBoxIconWarning)
		}
	case "open_location":
		path := fileMessagePath(m)
		if path == "" {
			return
		}
		if err := core.OpenFileLocation(path); err != nil {
			walk.MsgBox(a.mw, "打开文件位置", "文件不存在或已被移动：\r\n"+path, walk.MsgBoxOK|walk.MsgBoxIconWarning)
		}
	case "accept", "retry_in":
		if err := a.acceptFileCompat(r.msgID); err != nil {
			walk.MsgBox(a.mw, "接收文件", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		}
	case "retry_out":
		if err := a.retryFileCompat(r.msgID); err != nil {
			walk.MsgBox(a.mw, "重试发送", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		}
	}
	a.refreshData(false)
	a.invalidateAll()
}

func (a *App) onChatMouseWheel(x, y int, button walk.MouseButton) {
	if a.railTab == "contacts" {
		return
	}
	delta := walk.MouseWheelEventDelta(button)
	if delta == 0 || a.selectedPeer == "" {
		return
	}
	a.closeChatMenu()
	maxScroll := a.chatContentH - a.chatViewportH
	if maxScroll < 0 {
		maxScroll = 0
	}
	cur := a.chatScrollTop
	if a.chatStick {
		cur = maxScroll
	}
	cur -= delta / 2
	if cur < 0 {
		cur = 0
	}
	if cur > maxScroll {
		cur = maxScroll
	}
	a.chatScrollTop = cur
	a.chatStick = cur >= maxScroll-1
	_ = a.chatView.Invalidate()
}
