package ui

import (
	"reflect"
	"testing"
)

func TestTokenizeRichTextDetectsLinks(t *testing.T) {
	text := "看这里 https://example.com/a?b=1 和 www.go.dev/doc。"
	tokens, interesting := tokenizeRichText(text)
	if !interesting {
		t.Fatal("text with links must use the rich layout")
	}
	var links []string
	for _, tok := range tokens {
		if tok.kind == richTokLink {
			links = append(links, tok.url)
		}
	}
	want := []string{"https://example.com/a?b=1", "www.go.dev/doc"}
	if !reflect.DeepEqual(links, want) {
		t.Fatalf("links = %v, want %v", links, want)
	}

	// Trailing sentence punctuation stays outside the link; balanced brackets
	// inside a URL are preserved while an unbalanced closing one is dropped.
	cases := map[string]string{
		"见 https://example.com/post).":                        "https://example.com/post",
		"https://en.wikipedia.org/wiki/Foo_(bar)":              "https://en.wikipedia.org/wiki/Foo_(bar)",
		"（https://example.com/x）":                              "https://example.com/x",
		"http://localhost:24256/status, ok":                    "http://localhost:24256/status",
		"just write www.example.com.":                          "www.example.com",
		"http://":                                              "",
		"www.onlytext":                                         "",
		"https://a.b/c\u3002结束":                                "https://a.b/c",
		"前文www.example.com不算链接":                             "www.example.com",
	}
	for input, wantURL := range cases {
		toks, _ := tokenizeRichText(input)
		got := ""
		for _, tok := range toks {
			if tok.kind == richTokLink {
				got = tok.url
				break
			}
		}
		if got != wantURL {
			t.Errorf("tokenizeRichText(%q) link = %q, want %q", input, got, wantURL)
		}
	}
}

func TestTokenizeRichTextDetectsEmoji(t *testing.T) {
	tokens, interesting := tokenizeRichText("你好😀👍🏽结束")
	if !interesting {
		t.Fatal("text with emoji must use the rich layout")
	}
	var emoji []string
	for _, tok := range tokens {
		if tok.kind == richTokEmoji {
			emoji = append(emoji, tok.text)
		}
	}
	want := []string{"😀👍🏽"}
	if !reflect.DeepEqual(emoji, want) {
		t.Fatalf("emoji tokens = %q, want %q", emoji, want)
	}

	if _, interesting := tokenizeRichText("普通的中文文本，没有链接也没有表情。"); interesting {
		t.Fatal("plain text must keep the DrawText path")
	}
}

func TestSplitEmojiClustersKeepsModifiers(t *testing.T) {
	got := splitEmojiClusters("👍🏽❤️😀")
	want := []string{"👍🏽", "❤️", "😀"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("clusters = %q, want %q", got, want)
	}
}

func TestNormalizeWebURL(t *testing.T) {
	if got := normalizeWebURL("www.example.com/a"); got != "http://www.example.com/a" {
		t.Fatalf("www link = %q", got)
	}
	if got := normalizeWebURL("https://example.com"); got != "https://example.com" {
		t.Fatalf("https link = %q", got)
	}
}

func TestEmojiPickerLayoutFitsViewport(t *testing.T) {
	a := &App{}
	for _, size := range [][2]int{{420, 531}, {700, 600}, {320, 360}} {
		w, h := size[0], size[1]
		panel, cells := a.emojiPickerLayout(w, h)
		if len(cells) != len(emojiPalette) {
			t.Fatalf("%dx%d: cells = %d, want %d", w, h, len(cells), len(emojiPalette))
		}
		if panel.Width <= 0 || panel.Height <= 0 {
			t.Fatalf("%dx%d: empty panel %+v", w, h, panel)
		}
		if panel.X < 0 || panel.Y < chatHeaderH {
			t.Fatalf("%dx%d: panel %+v escapes the chat viewport", w, h, panel)
		}
		if panel.X+panel.Width > w || panel.Y+panel.Height > h {
			t.Fatalf("%dx%d: panel %+v exceeds the viewport", w, h, panel)
		}
		for i, c := range cells {
			if c.X < panel.X || c.Y < panel.Y || c.X+c.Width > panel.X+panel.Width || c.Y+c.Height > panel.Y+panel.Height {
				t.Fatalf("%dx%d: cell %d %+v escapes panel %+v", w, h, i, c, panel)
			}
		}
	}
}
