package ui

import (
	"strings"

	"github.com/lxn/walk"
)

// Rich-text rendering for chat bubbles.
//
// Plain messages keep the original single DrawText word-break call. Messages
// that contain a web link or an emoji rune go through this small line layout
// instead, so that links can be painted blue and underlined with clickable hit
// regions, and emoji can be drawn with the dedicated Segoe UI Emoji font
// (Microsoft YaHei UI itself carries no emoji glyphs).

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
	text string
	kind richTokenKind
	url  string
}

type richSegment struct {
	text string
	kind richRunKind
	url  string
	x    int
	y    int
	w    int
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
			tokens = append(tokens, richToken{text: "\n", kind: richTokNewline})
			i++
		case isRichSpaceRune(r):
			j := i
			for j < len(runes) && isRichSpaceRune(runes[j]) {
				j++
			}
			tokens = append(tokens, richToken{text: strings.Repeat(" ", j-i), kind: richTokSpace})
			i = j
		default:
			if i == 0 || !isRichWordRune(runes[i-1]) {
				if end, u, ok := scanURLAt(runes, i); ok {
					tokens = append(tokens, richToken{text: string(runes[i:end]), kind: richTokLink, url: u})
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
				tokens = append(tokens, richToken{text: string(runes[i:j]), kind: richTokEmoji})
				interesting = true
				i = j
				continue
			}
			if isRichWordRune(r) {
				j := i
				for j < len(runes) && isRichWordRune(runes[j]) && !isEmojiRune(runes[j]) {
					j++
				}
				tokens = append(tokens, richToken{text: string(runes[i:j]), kind: richTokWord})
				i = j
				continue
			}
			// Single non-ASCII, non-emoji rune (CJK, fullwidth punctuation, …).
			tokens = append(tokens, richToken{text: string(r), kind: richTokWord})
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
		for _, c := range splitEmojiClusters(tok.text) {
			pieces = append(pieces, richToken{text: c, kind: tok.kind, url: tok.url})
		}
		return pieces
	}
	for _, r := range tok.text {
		pieces = append(pieces, richToken{text: string(r), kind: tok.kind, url: tok.url})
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
// a positioned segment; link segments keep their full URL for click handling.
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
	addSegment := func(text string, kind richRunKind, url string, w int) {
		lay.segments = append(lay.segments, richSegment{
			text: text, kind: kind, url: url, x: x, y: line * lineH, w: w,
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
			flushChunk := func() {
				if chunkText == "" {
					return
				}
				addSegment(chunkText, kind, tok.url, chunkW)
				chunkText, chunkW = "", 0
			}
			for _, piece := range splitRichTokenPieces(tok) {
				pw := a.measureRichToken(canvas, piece, normal, emoji)
				if maxWidth > 0 && chunkW > 0 && x+chunkW+pw > maxWidth {
					flushChunk()
					flushLine()
				}
				chunkText += piece.text
				chunkW += pw
			}
			flushChunk()
			continue
		}
		x += pendingSpace
		pendingSpace = 0
		addSegment(tok.text, kind, tok.url, w)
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
	return lay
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
