package ui

import "testing"

func TestAvatarMenuLayoutFitsConversationColumn(t *testing.T) {
	for _, width := range []int{300, 320, 360} {
		card, items := avatarMenuLayoutFor(width)
		if len(items) != 2 {
			t.Fatalf("width %d: avatar menu should expose exactly 2 rows (个人资料 / 退出 XChat), got %d", width, len(items))
		}
		if card.X < 0 || card.X+card.Width > width {
			t.Errorf("width %d: card %+v overflows conversation column", width, card)
		}
		if card.Y < 0 || card.Height <= 0 {
			t.Errorf("width %d: invalid card geometry %+v", width, card)
		}
		for i, r := range items {
			if r.Width <= 0 || r.Height <= 0 {
				t.Errorf("width %d: item %d has empty bounds %+v", width, i, r)
			}
			if r.X < card.X || r.X+r.Width > card.X+card.Width || r.Y < card.Y || r.Y+r.Height > card.Y+card.Height {
				t.Errorf("width %d: item %d %+v lies outside card %+v", width, i, r, card)
			}
			if i > 0 {
				prev := items[i-1]
				if r.Y < prev.Y+prev.Height {
					t.Errorf("width %d: item %d overlaps previous item", width, i)
				}
			}
		}
		// The divider sits between 个人资料 and the quit row; there is no
		// duplicate 设置 entry in the account popover.
		if !(items[0].Y+items[0].Height < card.Y+avatarMenuDividerY && card.Y+avatarMenuDividerY < items[1].Y) {
			t.Errorf("width %d: divider y=%d is not between 个人资料 and 退出 XChat rows", width, card.Y+avatarMenuDividerY)
		}
	}
}
