package ui

import (
	"github.com/lxn/walk"

	"qingchat/internal/model"
)

// chatTextLayoutCache keeps the laid-out text of one message keyed by its
// content/DPI so repeated repaints (hover, selection drags, scrolling) do not
// re-measure every glyph. Width-dependent wrapping is cached separately and
// recomputed when the bubble's text width changes.
type chatTextLayoutCache struct {
	text     string
	dpi      int
	natural  *richTextLayout
	naturalW int
	textW    int
	wrapped  *richTextLayout
}

// chatTextLayout returns the unwrapped layout of m (and its natural width),
// building and caching it on first use.
func (a *App) chatTextLayout(canvas *walk.Canvas, m *model.ChatMessage) (*richTextLayout, int) {
	dpi := canvas.DPI()
	if a.chatLayoutCache == nil {
		a.chatLayoutCache = make(map[string]*chatTextLayoutCache)
	}
	e := a.chatLayoutCache[m.ID]
	if e == nil || e.text != m.Text || e.dpi != dpi {
		tokens, _ := tokenizeRichText(m.Text)
		lay := a.wrapRichText(canvas, tokens, 0)
		e = &chatTextLayoutCache{text: m.Text, dpi: dpi, natural: &lay, naturalW: lay.width}
		a.chatLayoutCache[m.ID] = e
	}
	return e.natural, e.naturalW
}

// chatWrappedLayout returns the layout wrapped to textW. When the bubble fits
// its natural width there is nothing to re-wrap and the natural layout is
// final; otherwise the wrapped result is cached per width.
func (a *App) chatWrappedLayout(canvas *walk.Canvas, m *model.ChatMessage, natural *richTextLayout, naturalW, textW int) *richTextLayout {
	if natural != nil && textW >= naturalW {
		return natural
	}
	e := a.chatLayoutCache[m.ID]
	if e != nil && e.wrapped != nil && e.textW == textW {
		return e.wrapped
	}
	tokens, _ := tokenizeRichText(m.Text)
	lay := a.wrapRichText(canvas, tokens, textW)
	if e != nil {
		e.textW = textW
		e.wrapped = &lay
	}
	return &lay
}

// pruneChatLayoutCache drops cached layouts for messages that are no longer
// part of the conversation being painted, keeping the cache bounded when
// switching between conversations.
func (a *App) pruneChatLayoutCache(msgs []*model.ChatMessage) {
	if len(a.chatLayoutCache) == 0 || len(a.chatLayoutCache) <= len(msgs)+64 {
		return
	}
	alive := make(map[string]struct{}, len(msgs))
	for _, m := range msgs {
		alive[m.ID] = struct{}{}
	}
	for id := range a.chatLayoutCache {
		if _, ok := alive[id]; !ok {
			delete(a.chatLayoutCache, id)
		}
	}
}
