package ui

import (
	"reflect"
	"testing"

	"github.com/lxn/walk"

	"qingchat/internal/model"
)

// selectionTestLayout mirrors the layout of "Hello World\n下一行" (15 runes):
// "Hello" and "World" on line 0, one CJK rune per segment on line 1.
func selectionTestLayout() *richTextLayout {
	return &richTextLayout{
		width: 84, height: 34, lineH: 17,
		segments: []richSegment{
			{text: "Hello", kind: richRunText, x: 0, y: 0, w: 40, runeStart: 0, runeLen: 5, adv: []int{0, 8, 16, 24, 32, 40}},
			{text: "World", kind: richRunText, x: 44, y: 0, w: 40, runeStart: 6, runeLen: 5, adv: []int{0, 8, 16, 24, 32, 40}},
			{text: "下", kind: richRunText, x: 0, y: 17, w: 14, runeStart: 12, runeLen: 1},
			{text: "一", kind: richRunText, x: 14, y: 17, w: 14, runeStart: 13, runeLen: 1},
			{text: "行", kind: richRunText, x: 28, y: 17, w: 14, runeStart: 14, runeLen: 1},
		},
	}
}

func TestRichTextPointToRune(t *testing.T) {
	lay := selectionTestLayout()
	const total = 15
	cases := []struct {
		x, y int
		want int
	}{
		{0, 5, 0},    // left edge of "Hello"
		{3, 5, 0},    // left half of 'H' snaps to boundary 0
		{5, 5, 1},    // right half of 'H' snaps to boundary 1
		{42, 5, 6},   // inside the space gap -> start of "World"
		{50, 5, 7},   // after the first letter of "World"
		{81, 5, 11},  // near the right edge of line 0
		{200, 5, 11}, // beyond the last segment of line 0
		{10, 20, 13}, // second line, inside "下" -> after it
		{10, -4, 0},  // above the first line snaps to the start
		{10, 90, 15}, // below the last line snaps to the end
	}
	for _, tc := range cases {
		if got := lay.pointToRune(tc.x, tc.y, total); got != tc.want {
			t.Errorf("pointToRune(%d,%d) = %d, want %d", tc.x, tc.y, got, tc.want)
		}
	}
	// An empty second line snaps to the end of the previous line.
	onlyLine0 := &richTextLayout{
		width: 84, height: 34, lineH: 17,
		segments: []richSegment{{text: "Hello", x: 0, y: 0, w: 40, runeStart: 0, runeLen: 5}},
	}
	if got := onlyLine0.pointToRune(10, 20, 15); got != 5 {
		t.Errorf("empty line pointToRune = %d, want 5", got)
	}
}

func TestRichTextSelectionRects(t *testing.T) {
	lay := selectionTestLayout()
	cases := []struct {
		name       string
		start, end int
		want       []walk.Rectangle
	}{
		{"word start", 0, 5, []walk.Rectangle{{X: 0, Y: 0, Width: 40, Height: 17}}},
		{"across words", 2, 8, []walk.Rectangle{{X: 16, Y: 0, Width: 44, Height: 17}}},
		{"tail plus next word", 4, 7, []walk.Rectangle{{X: 32, Y: 0, Width: 20, Height: 17}}},
		{"both lines", 0, 15, []walk.Rectangle{
			{X: 0, Y: 0, Width: 84, Height: 17},
			{X: 0, Y: 17, Width: 42, Height: 17},
		}},
		{"from newline to end", 11, 15, []walk.Rectangle{{X: 0, Y: 17, Width: 42, Height: 17}}},
		{"only space", 5, 6, nil},
		{"collapsed", 3, 3, nil},
	}
	for _, tc := range cases {
		got := lay.selectionRects(tc.start, tc.end)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: selectionRects(%d,%d) = %+v, want %+v", tc.name, tc.start, tc.end, got, tc.want)
		}
	}
}

func TestRichTextRunePoint(t *testing.T) {
	lay := selectionTestLayout()
	const total = 15
	cases := []struct {
		k    int
		want [2]int
	}{
		{0, [2]int{0, 8}},
		{6, [2]int{44, 8}},
		{12, [2]int{0, 25}},
		{15, [2]int{42, 25}},
	}
	for _, tc := range cases {
		x, y := lay.runePoint(tc.k, total)
		if x != tc.want[0] || y != tc.want[1] {
			t.Errorf("runePoint(%d) = (%d,%d), want (%d,%d)", tc.k, x, y, tc.want[0], tc.want[1])
		}
	}
}

func TestTokenizeRichTextRuneOffsets(t *testing.T) {
	tokens, _ := tokenizeRichText("a\r\nb 中c")
	want := []struct {
		text  string
		start int
	}{
		{"a", 0},
		{"\n", 2},
		{"b", 3},
		{" ", 4},
		{"中", 5},
		{"c", 6},
	}
	if len(tokens) != len(want) {
		t.Fatalf("tokens = %+v", tokens)
	}
	for i, tok := range tokens {
		if tok.text != want[i].text || tok.start != want[i].start {
			t.Errorf("token %d = (%q,start=%d), want (%q,start=%d)", i, tok.text, tok.start, want[i].text, want[i].start)
		}
	}
}

func TestSelectedTextRuneRange(t *testing.T) {
	msg := &model.ChatMessage{ID: "m1", Kind: model.KindText, Text: "Hello World\n下一行"}
	a := &App{selMsgID: "m1", selStart: 2, selEnd: 8}
	if got := a.selectedText(msg); got != "llo Wo" {
		t.Fatalf("selectedText = %q, want %q", got, "llo Wo")
	}
	// Another message id never uses this selection.
	other := &model.ChatMessage{ID: "m2", Text: "Hello World\n下一行"}
	if got := a.selectedText(other); got != "" {
		t.Fatalf("selectedText(other) = %q, want empty", got)
	}
	// Out-of-range bounds clamp instead of panicking.
	a.selStart, a.selEnd = 10, 999
	if got := a.selectedText(msg); got != "d\n下一行" {
		t.Fatalf("clamped selectedText = %q", got)
	}
	// Collapsed or reversed ranges select nothing.
	a.selStart, a.selEnd = 4, 4
	if got := a.selectedText(msg); got != "" {
		t.Fatalf("collapsed selectedText = %q, want empty", got)
	}
	a.selStart, a.selEnd = 0, 5
	a.selMsgID = "m1"
	if got := a.selectedText(msg); got != "Hello" {
		t.Fatalf("prefix selectedText = %q", got)
	}
}
