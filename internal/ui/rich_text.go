package ui

import (
	"strings"

	"github.com/lxn/walk"
)

// Rich-text layout and painting for chat bubbles.
//
// Every text message is laid out as a run of positioned segments: links are
// painted blue and underlined with clickable hit regions, emoji are drawn with
// the dedicated Segoe UI Emoji font (Microsoft YaHei UI itself carries no
// emoji glyphs), and the per-rune geometry powers mouse text selection
// (drag / double-click select all, copy from the context menu).

type richRunKind uint8

const (
	richRunText richRunKind = iota
	richRunLink
	richRunEmoji
)

type richTokenKind uint8

const (
	richTokWord richTokenKind = iota
	richTokSpace
	richTokNewline
	richTokLink
	richTokEmoji
)

type richToken struct {
	text  string
	kind  richTokenKind
	url   string
	start int // rune offset of text[0] in the original message text
}

type richSegment struct {
	text      string
	kind      richRunKind
	url       string
	x         int
	y         int
	w         int
	runeStart int   // rune offset of the first rune in the original message text
	runeLen   int   // number of runes in this segment
	adv       []int // cumulative x offsets per rune boundary (len runeLen+1), nil when runeLen <= 1
}

type richTextLayout struct {
	segments []richSegment
	width    int
	height   int
	lineH    int
}

// tfLeftTopLine draws one single-line token anchored at the top-left of its
// rect, which keeps mixed normal/emoji fonts on the same top edge.
const tfLeftTopLine = walk.TextLeft | walk.TextTop | walk.TextSingleLine | walk.TextNoPrefix

// isEmojiRune reports whether r belongs to a Unicode emoji presentation block
// or is an emoji modifier / joiner that must travel with an adjacent emoji.
func isEmojiRune(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF: // pictographs, emoticons, transport, symbols
		return true
	case r >= 0x2600 && r <= 0x27BF: // miscellaneous symbols and dingbats
		return true
	case r >= 0x2300 && r <= 0x23BF: // watch, hourglass, keyboard, media controls
		return true
	case r >= 0x2B00 && r <= 0x2BFF: // stars, arrows, squares
		return true
	case r >= 0x2190 && r <= 0x21FF: // arrows
		return true
	case r == 0x200D || r == 0xFE0E || r == 0xFE0F || r == 0x20E3:
		return true
	}
	return false
}

func isRichWordRune(r rune) bool {
	return r > 0x20 && r < 0x7f
}

func isRichSpaceRune(r rune) bool {
	return r == ' ' || r == '\t' || r == '\u00a0' || r == '\u3000'
}

func isURLRune(r rune) bool {
	if r <= 0x20 || r >= 0x7f {
		return false
	}
	return !strings.ContainsRune("<>\"`", r)
}

func countRunes(rs []rune, target rune) int {
	n := 0
	for _, r := range rs {
		if r == target {
			n++
		}
	}
	return n
}

// scanURLAt recognizes a web URL starting at rune index start: http://,
// https:// or www. followed by a run of ASCII URL characters. Trailing
// sentence punctuation and unbalanced closing brackets are left out.
func scanURLAt(runes []rune, start int) (end int, url string, ok bool) {
	rest := strings.ToLower(string(runes[start:]))
	prefixLen := 0
	needsDot := false
	switch {
	case strings.HasPrefix(rest, "https://"):
		prefixLen = 8
	case strings.HasPrefix(rest, "http://"):
		prefixLen = 7
	case strings.HasPrefix(rest, "www."):
		prefixLen = 4
		needsDot = true
	default:
		return 0, "", false
	}
	j := start
	for j < len(runes) && isURLRune(runes[j]) {
		j++
	}
	for j > start+prefixLen {
		last := runes[j-1]
		if strings.ContainsRune(".,;:!?'\"*", last) {
			j--
			continue
		}
		if last == ')' && countRunes(runes[start:j], ')') > countRunes(runes[start:j], '(') {
			j--
			continue
		}
		if last == ']' && countRunes(runes[start:j], ']') > countRunes(runes[start:j], '[') {
			j--
			continue
		}
		if last == '}' && countRunes(runes[start:j], '}') > countRunes(runes[start:j], '{') {
			j--
			continue
		}
		break
	}
	if j <= start+prefixLen {
		return 0, "", false
	}
	body := runes[start:j]
	if needsDot && !strings.Contains(string(body[prefixLen:]), ".") {
		return 0, "", false
	}
	return j, string(body), true
}

// tokenizeRichText splits text into wrap units. The bool reports whether the
// text contains anything the rich layout exists for (a link or an emoji).
func tokenizeRichText(text string) ([]richToken, bool) {
	runes := []rune(text)
	tokens := make([]richToken, 0, len(runes))
	interesting := false
	i := 0
	for i < len(runes) {
		r := runes[i]
		switch {
		case r == '\r':
			i++
		case r == '\n':
			tokens = append(tokens, richToken{text: "\n", kind: richTokNewline, start: i})
			i++
		case isRichSpaceRune(r):
			j := i
			for j < len(runes) && isRichSpaceRune(runes[j]) {
				j++
			}
			tokens = append(tokens, richToken{text: strings.Repeat(" ", j-i), kind: richTokSpace, start: i})
			i = j
		default:
			if i == 0 || !isRichWordRune(runes[i-1]) {
				if end, u, ok := scanURLAt(runes, i); ok {
					tokens = append(tokens, richToken{text: string(runes[i:end]), kind: richTokLink, url: u, start: i})
					interesting = true
					i = end
					continue
				}
			}
			if isEmojiRune(r) {
				j := i
				for j < len(runes) && isEmojiRune(runes[j]) {
					j++
				}
				tokens = append(tokens, richToken{text: string(runes[i:j]), kind: richTokEmoji, start: i})
				interesting = true
				i = j
				continue
			}
			if isRichWordRune(r) {
				j := i
				for j < len(runes) && isRichWordRune(runes[j]) && !isEmojiRune(runes[j]) {
					j++
				}
				tokens = append(tokens, richToken{text: string(runes[i:j]), kind: richTokWord, start: i})
				i = j
				continue
			}
			// Single non-ASCII, non-emoji rune (CJK, fullwidth punctuation, …).
			tokens = append(tokens, richToken{text: string(r), kind: richTokWord, start: i})
			i++
		}
	}
	return tokens, interesting
}

// splitEmojiClusters keeps variation selectors, skin tones, keycaps and ZWJ
// sequences attached to their base emoji when a long emoji run has to wrap.
func splitEmojiClusters(s string) []string {
	runes := []rune(s)
	out := make([]string, 0, len(runes))
	var cur []rune
	for _, r := range runes {
		if len(cur) == 0 {
			cur = append(cur, r)
			continue
		}
		prev := cur[len(cur)-1]
		if r == 0xFE0E || r == 0xFE0F || r == 0x20E3 || (r >= 0x1F3FB && r <= 0x1F3FF) || prev == 0x200D || r == 0x200D {
			cur = append(cur, r)
			continue
		}
		out = append(out, string(cur))
		cur = cur[:0]
		cur = append(cur, r)
	}
	if len(cur) > 0 {
		out = append(out, string(cur))
	}
	return out
}

func splitRichTokenPieces(tok richToken) []richToken {
	pieces := make([]richToken, 0)
	if tok.kind == richTokEmoji {
		off := 0
		for _, c := range splitEmojiClusters(tok.text) {
			pieces = append(pieces, richToken{text: c, kind: tok.kind, url: tok.url, start: tok.start + off})
			off += len([]rune(c))
		}
		return pieces
	}
	for i, r := range []rune(tok.text) {
		pieces = append(pieces, richToken{text: string(r), kind: tok.kind, url: tok.url, start: tok.start + i})
	}
	return pieces
}

func (a *App) richTextFonts() (normal, emoji *walk.Font) {
	normal = a.fonts.body
	emoji = a.fonts.emoji
	if emoji == nil {
		emoji = normal
	}
	return normal, emoji
}

func measureSingleLine(canvas *walk.Canvas, text string, font *walk.Font) (int, bool) {
	if font == nil || text == "" {
		return 0, false
	}
	m, ok := measureText(canvas, text, font, walk.Rectangle{X: 0, Y: 0, Width: 100000, Height: 1000}, walk.TextSingleLine|walk.TextNoPrefix|walk.TextLeft)
	if !ok {
		return 0, false
	}
	return m.Width, true
}

func (a *App) richSpaceWidth(canvas *walk.Canvas, normal *walk.Font) int {
	if w, ok := measureSingleLine(canvas, "A A", normal); ok {
		if w2, ok2 := measureSingleLine(canvas, "AA", normal); ok2 && w > w2 {
			return w - w2
		}
	}
	return 4
}

func (a *App) measureRichToken(canvas *walk.Canvas, tok richToken, normal, emoji *walk.Font) int {
	switch tok.kind {
	case richTokSpace:
		n := len([]rune(tok.text))
		if n < 1 {
			n = 1
		}
		return a.richSpaceWidth(canvas, normal) * n
	case richTokEmoji:
		if w, ok := measureSingleLine(canvas, tok.text, emoji); ok && w > 0 {
			return w
		}
	case richTokLink, richTokWord:
		if w, ok := measureSingleLine(canvas, tok.text, normal); ok && w > 0 {
			return w
		}
	}
	if w, ok := measureSingleLine(canvas, tok.text, normal); ok && w > 0 {
		return w
	}
	return 10 * len([]rune(tok.text))
}

// richLineHeight is the height of one wrapped text line in the chat body font.
func (a *App) richLineHeight(canvas *walk.Canvas, normal *walk.Font) int {
	if m, ok := measureText(canvas, "国Ag", normal, walk.Rectangle{X: 0, Y: 0, Width: 1000, Height: 1000}, walk.TextSingleLine|walk.TextNoPrefix|walk.TextLeft); ok && m.Height > 0 {
		return m.Height
	}
	return 17
}

// wrapRichText lays the tokens out into lines no wider than maxWidth (0 means
// no wrapping, used to measure the natural bubble width). Every token becomes
// a positioned segment carrying its rune range in the original message text,
// so the same layout also drives mouse selection and copy.
func (a *App) wrapRichText(canvas *walk.Canvas, tokens []richToken, maxWidth int) richTextLayout {
	normal, emoji := a.richTextFonts()
	lineH := a.richLineHeight(canvas, normal)
	lay := richTextLayout{lineH: lineH}
	x := 0
	line := 0
	maxLineW := 0
	pendingSpace := 0
	lineHasContent := false

	flushLine := func() {
		if x > maxLineW {
			maxLineW = x
		}
		line++
		x = 0
		pendingSpace = 0
		lineHasContent = false
	}
	addSegment := func(text string, kind richRunKind, url string, w, runeStart int) {
		lay.segments = append(lay.segments, richSegment{
			text: text, kind: kind, url: url, x: x, y: line * lineH, w: w,
			runeStart: runeStart, runeLen: len([]rune(text)),
		})
		x += w
		if x > maxLineW {
			maxLineW = x
		}
		lineHasContent = true
	}

	for _, tok := range tokens {
		switch tok.kind {
		case richTokNewline:
			flushLine()
			continue
		case richTokSpace:
			if lineHasContent {
				pendingSpace += a.measureRichToken(canvas, tok, normal, emoji)
			}
			continue
		}
		kind := richRunText
		switch tok.kind {
		case richTokLink:
			kind = richRunLink
		case richTokEmoji:
			kind = richRunEmoji
		}
		w := a.measureRichToken(canvas, tok, normal, emoji)
		if maxWidth > 0 && lineHasContent && x+pendingSpace+w > maxWidth {
			flushLine()
		}
		if maxWidth > 0 && w > maxWidth {
			// The token alone is wider than a whole line: break it into
			// clusters and greedily merge them into one segment per line so a
			// wrapped link keeps one hit region per painted line instead of
			// one per character.
			x += pendingSpace
			pendingSpace = 0
			chunkText := ""
			chunkW := 0
			chunkStart := tok.start
			flushChunk := func() {
				if chunkText == "" {
					return
				}
				addSegment(chunkText, kind, tok.url, chunkW, chunkStart)
				chunkText, chunkW = "", 0
			}
			for _, piece := range splitRichTokenPieces(tok) {
				pw := a.measureRichToken(canvas, piece, normal, emoji)
				if maxWidth > 0 && chunkW > 0 && x+chunkW+pw > maxWidth {
					flushChunk()
					flushLine()
					chunkStart = piece.start
				}
				if chunkText == "" {
					chunkStart = piece.start
				}
				chunkText += piece.text
				chunkW += pw
			}
			flushChunk()
			continue
		}
		x += pendingSpace
		pendingSpace = 0
		addSegment(tok.text, kind, tok.url, w, tok.start)
	}
	if lineHasContent || x > 0 {
		if x > maxLineW {
			maxLineW = x
		}
		line++
	}
	lay.width = maxLineW
	lay.height = line * lineH
	if lay.height <= 0 {
		lay.height = lineH
	}
	a.computeSegmentAdvances(canvas, &lay, normal, emoji)
	return lay
}

// computeSegmentAdvances records cumulative per-rune x offsets for segments
// holding more than one rune so hit-testing and selection highlight can split
// a word/URL at exact character boundaries without a canvas.
func (a *App) computeSegmentAdvances(canvas *walk.Canvas, lay *richTextLayout, normal, emoji *walk.Font) {
	if lay == nil {
		return
	}
	for i := range lay.segments {
		seg := &lay.segments[i]
		if seg.runeLen <= 1 {
			continue
		}
		rs := []rune(seg.text)
		font := normal
		if seg.kind == richRunEmoji {
			font = emoji
		}
		adv := make([]int, seg.runeLen+1)
		for k := 1; k < seg.runeLen; k++ {
			if w, ok := measureSingleLine(canvas, string(rs[:k]), font); ok && w >= 0 && w <= seg.w {
				adv[k] = w
			} else {
				adv[k] = seg.w * k / seg.runeLen
			}
		}
		adv[seg.runeLen] = seg.w
		seg.adv = adv
	}
}

// runeEnd returns the exclusive rune end offset of the segment.
func (s richSegment) runeEnd() int { return s.runeStart + s.runeLen }

// xAt returns the absolute layout x of the rune boundary k within the segment.
func (s richSegment) xAt(k int) int {
	if k <= 0 {
		return s.x
	}
	if k >= s.runeLen {
		return s.x + s.w
	}
	if len(s.adv) == s.runeLen+1 {
		return s.x + s.adv[k]
	}
	if s.runeLen <= 0 {
		return s.x
	}
	return s.x + s.w*k/s.runeLen
}

// pointToRune maps a layout-local point to the nearest rune boundary in
// [0, totalRunes]. Points above the first line snap to 0 and points below the
// last line snap to totalRunes (standard text-selection clamping).
func (lay *richTextLayout) pointToRune(x, y, totalRunes int) int {
	if lay == nil || len(lay.segments) == 0 || totalRunes <= 0 {
		return 0
	}
	lineH := lay.lineH
	if lineH <= 0 {
		lineH = 17
	}
	lines := lay.height / lineH
	if lines < 1 {
		lines = 1
	}
	if y < 0 {
		return 0
	}
	if y >= lines*lineH {
		return totalRunes
	}
	line := y / lineH
	var onLine []richSegment
	for _, seg := range lay.segments {
		if seg.y/lineH == line {
			onLine = append(onLine, seg)
		}
	}
	if len(onLine) == 0 {
		// Empty line: snap to the start of the next non-empty line, else the
		// end of the previous one.
		nextStart := totalRunes
		prevEnd := 0
		havePrev := false
		for _, seg := range lay.segments {
			l := seg.y / lineH
			if l > line && seg.runeStart < nextStart {
				nextStart = seg.runeStart
			} else if l < line {
				prevEnd = seg.runeEnd()
				havePrev = true
			}
		}
		if nextStart < totalRunes {
			return nextStart
		}
		if havePrev {
			return prevEnd
		}
		return 0
	}
	for _, seg := range onLine {
		if x < seg.x {
			return seg.runeStart
		}
		if x >= seg.x+seg.w {
			continue
		}
		local := x - seg.x
		bestK := 0
		bestD := local
		for k := 1; k <= seg.runeLen; k++ {
			d := local - (seg.xAt(k) - seg.x)
			if d < 0 {
				d = -d
			}
			if d < bestD {
				bestD = d
				bestK = k
			}
		}
		return seg.runeStart + bestK
	}
	last := onLine[len(onLine)-1]
	return last.runeEnd()
}

// selectionRects returns one horizontal rectangle per text line covering the
// selected rune range [start, end), in layout-local coordinates.
func (lay *richTextLayout) selectionRects(start, end int) []walk.Rectangle {
	if lay == nil || start >= end || len(lay.segments) == 0 {
		return nil
	}
	lineH := lay.lineH
	if lineH <= 0 {
		lineH = 17
	}
	lines := lay.height / lineH
	if lines < 1 {
		lines = 1
	}
	rects := make([]walk.Rectangle, 0, lines)
	for line := 0; line < lines; line++ {
		var first, last *richSegment
		for i := range lay.segments {
			seg := &lay.segments[i]
			if seg.y/lineH != line {
				continue
			}
			if seg.runeEnd() <= start || seg.runeStart >= end {
				continue
			}
			if first == nil {
				first = seg
			}
			last = seg
		}
		if first == nil || last == nil {
			continue
		}
		left := first.x
		if start > first.runeStart {
			left = first.xAt(start - first.runeStart)
		}
		right := last.x + last.w
		if end < last.runeEnd() {
			right = last.xAt(end - last.runeStart)
		}
		if right > left {
			rects = append(rects, walk.Rectangle{X: left, Y: line * lineH, Width: right - left, Height: lineH})
		}
	}
	if len(rects) == 0 {
		return nil
	}
	return rects
}

// runePoint returns a layout-local caret point (line vertical centre) at rune
// boundary k. Used by automation to drive real mouse drags/double-clicks.
func (lay *richTextLayout) runePoint(k, totalRunes int) (int, int) {
	if lay == nil || len(lay.segments) == 0 {
		return 0, 0
	}
	lineH := lay.lineH
	if lineH <= 0 {
		lineH = 17
	}
	if totalRunes > 0 {
		if k < 0 {
			k = 0
		}
		if k > totalRunes {
			k = totalRunes
		}
	}
	var cand *richSegment
	for i := range lay.segments {
		seg := &lay.segments[i]
		if k >= seg.runeStart && k <= seg.runeEnd() {
			cand = seg
		}
	}
	if cand == nil {
		cand = &lay.segments[len(lay.segments)-1]
	}
	return cand.xAt(k - cand.runeStart), cand.y + lineH/2
}

// paintRichText draws a wrapped rich layout at (x0, y0) and records one
// clickable hit region per link fragment (also on wrapped link lines).
func (a *App) paintRichText(canvas *walk.Canvas, lay *richTextLayout, x0, y0 int, msgID string) {
	if lay == nil {
		return
	}
	normal, emoji := a.richTextFonts()
	for _, seg := range lay.segments {
		font := normal
		color := colText
		switch seg.kind {
		case richRunLink:
			color = colAccentText
		case richRunEmoji:
			font = emoji
		}
		r := a.rect(x0+seg.x, y0+seg.y, seg.w+2, lay.lineH+4)
		drawText(canvas, seg.text, font, color, r, tfLeftTopLine)
		if seg.kind == richRunLink {
			uy := y0 + seg.y + lay.lineH - 2
			fillRect(canvas, a.brush(colAccentText), x0+seg.x, uy, seg.w, 1)
			a.hitRegions = append(a.hitRegions, chatHitRegion{
				rect:   a.rect(x0+seg.x, y0+seg.y, seg.w, lay.lineH),
				msgID:  msgID,
				action: "open_url",
				url:    seg.url,
			})
		}
	}
}

// normalizeWebURL turns a detected "www.…" link into an absolute http URL.
func normalizeWebURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(raw), "www.") {
		return "http://" + raw
	}
	return raw
}
