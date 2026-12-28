package ui

import (
	"errors"
	"strings"
	"testing"

	"github.com/lxn/walk"

	"qingchat/internal/feiq"
	"qingchat/internal/model"
)

// fakeFeiqCompat is a UI-seam double: these tests only exercise
// Config/Status/ApplyConfig and never open a socket or send a packet.
type fakeFeiqCompat struct {
	cfg      feiq.Config
	status   feiq.Status
	applyErr error
	applied  []feiq.Config
	calls    int
}

func (f *fakeFeiqCompat) Events() <-chan struct{} { return nil }
func (f *fakeFeiqCompat) Config() feiq.Config     { return f.cfg }
func (f *fakeFeiqCompat) Status() feiq.Status     { return f.status }
func (f *fakeFeiqCompat) Snapshot() feiq.Snapshot { return feiq.Snapshot{} }
func (f *fakeFeiqCompat) ApplyConfig(cfg feiq.Config) error {
	f.calls++
	f.applied = append(f.applied, cfg)
	if f.applyErr != nil {
		return f.applyErr
	}
	f.cfg = cfg
	return nil
}
func (f *fakeFeiqCompat) SendText(string, string) (*model.ChatMessage, error) {
	return nil, errors.New("fake: SendText not used")
}
func (f *fakeFeiqCompat) SendFiles(string, []string) ([]*model.ChatMessage, error) {
	return nil, errors.New("fake: SendFiles not used")
}
func (f *fakeFeiqCompat) AcceptFile(string, string) error {
	return errors.New("fake: AcceptFile not used")
}
func (f *fakeFeiqCompat) RetryFile(string) error {
	return errors.New("fake: RetryFile not used")
}
func (f *fakeFeiqCompat) MarkRead(string) {}
func (f *fakeFeiqCompat) DeleteConversation(string) (int, error) {
	return 0, errors.New("fake: DeleteConversation not used")
}
func (f *fakeFeiqCompat) ForgetOfflinePeer(string) (int, error) {
	return 0, errors.New("fake: ForgetOfflinePeer not used")
}
func (f *fakeFeiqCompat) SetNickname(string) error {
	return errors.New("fake: SetNickname not used")
}
func (f *fakeFeiqCompat) StartupPromptDismissed() bool { return false }
func (f *fakeFeiqCompat) DismissStartupPrompt() error {
	return errors.New("fake: DismissStartupPrompt not used")
}
func (f *fakeFeiqCompat) ResetForFactory() error {
	return errors.New("fake: ResetForFactory not used")
}

// saveFeiqDraftForTest mirrors the decision half of 保存并应用: validate the
// port, then forward enabled/port (peers come from the shared 好友与网段).
func saveFeiqDraftForTest(t *testing.T, f FeiqCompat, enabled bool, portText string, quicPort, discoveryPort int) error {
	t.Helper()
	port, msg := validateFeiqPort(portText, quicPort, discoveryPort)
	if msg != "" {
		return errors.New(msg)
	}
	return feiqApplyConfig(f, feiq.Config{Enabled: enabled, Port: port})
}

func TestFeiqPortValidation(t *testing.T) {
	const quic, discovery = 24256, 24255
	for _, tc := range []struct {
		text string
		want int
	}{
		{"1425", 1425},
		{" 25000 ", 25000},
		{"1", 1},
		{"65535", 65535},
	} {
		got, msg := validateFeiqPort(tc.text, quic, discovery)
		if msg != "" || got != tc.want {
			t.Errorf("validateFeiqPort(%q) = (%d, %q), want (%d, empty)", tc.text, got, msg, tc.want)
		}
	}
	for _, text := range []string{"", "   ", "0", "65536", "99999", "abc", "12a", "2 4", "-1", "123456", "１２３"} {
		if _, msg := validateFeiqPort(text, quic, discovery); msg == "" {
			t.Errorf("validateFeiqPort(%q) accepted, want inline error", text)
		}
	}
	if _, msg := validateFeiqPort("24256", quic, discovery); !strings.Contains(msg, "连接端口") || !strings.Contains(msg, "请换一个") {
		t.Errorf("QUIC port collision error = %q, want friendly 连接端口 hint", msg)
	}
	if _, msg := validateFeiqPort("24255", quic, discovery); !strings.Contains(msg, "发现端口") || !strings.Contains(msg, "请换一个") {
		t.Errorf("discovery port collision error = %q, want friendly 发现端口 hint", msg)
	}
}

func TestFeiqApplyConfigUsesSeamAndPreservesErrors(t *testing.T) {
	fake := &fakeFeiqCompat{cfg: feiq.Config{Enabled: false, Port: 1425}}
	if err := saveFeiqDraftForTest(t, fake, true, " 1426 ", 24256, 24255); err != nil {
		t.Fatalf("valid draft: unexpected error: %v", err)
	}
	want := feiq.Config{Enabled: true, Port: 1426}
	if fake.calls != 1 || len(fake.applied) != 1 || fake.applied[0] != want {
		t.Fatalf("ApplyConfig calls=%d applied=%+v, want exactly [%+v]", fake.calls, fake.applied, want)
	}
	if fake.cfg != want {
		t.Fatalf("saved config = %+v, want %+v", fake.cfg, want)
	}

	// Disabling still forwards the validated port.
	off := &fakeFeiqCompat{cfg: want}
	if err := saveFeiqDraftForTest(t, off, false, "1425", 24256, 24255); err != nil {
		t.Fatalf("disable draft: unexpected error: %v", err)
	}
	if got := off.cfg; got != (feiq.Config{Enabled: false, Port: 1425}) {
		t.Fatalf("disabled config = %+v", got)
	}

	// ApplyConfig failure: the engine's text is kept (folded to one line) and
	// the old config stays in place, so the dialog can show it inline and stay
	// open with the user's draft untouched.
	occupied := &fakeFeiqCompat{
		cfg:      feiq.Config{Enabled: false, Port: 1425},
		applyErr: errors.New("监听端口 1425 失败：端口已被占用。\n请先退出飞秋程序后再试。"),
	}
	err := saveFeiqDraftForTest(t, occupied, true, "1425", 24256, 24255)
	if err == nil {
		t.Fatal("ApplyConfig failure must surface as an inline error")
	}
	if got, want := err.Error(), "监听端口 1425 失败：端口已被占用。 请先退出飞秋程序后再试。"; got != want {
		t.Fatalf("ApplyConfig error text = %q, want %q", got, want)
	}
	if occupied.calls != 1 {
		t.Fatalf("ApplyConfig called %d times, want 1", occupied.calls)
	}
	if occupied.cfg.Enabled || occupied.cfg.Port != 1425 {
		t.Fatalf("failed apply mutated the saved config: %+v", occupied.cfg)
	}

	// Invalid / colliding ports never reach ApplyConfig.
	for _, tc := range []struct {
		port    string
		wantSub string
	}{
		{"0", "1–65535"},
		{"65536", "1–65535"},
		{"abc", "1–65535"},
		{"24256", "连接端口"},
		{"24255", "发现端口"},
	} {
		guarded := &fakeFeiqCompat{cfg: feiq.Config{Enabled: false, Port: 1425}}
		err := saveFeiqDraftForTest(t, guarded, true, tc.port, 24256, 24255)
		if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
			t.Errorf("port %q error = %v, want text containing %q", tc.port, err, tc.wantSub)
		}
		if guarded.calls != 0 {
			t.Errorf("port %q reached ApplyConfig %d times, want 0", tc.port, guarded.calls)
		}
	}

	// Missing engine: an inline error, never a panic or a network call.
	if err := feiqApplyConfig(nil, feiq.Config{Enabled: true, Port: 1426}); err == nil || !strings.Contains(err.Error(), "未启用") {
		t.Fatalf("nil engine error = %v, want inline 未启用 text", err)
	}
}

func TestFeiqCardStatus(t *testing.T) {
	text, tone := feiqCardStatus(feiq.Status{})
	if text != "未启用 · 共用好友与网段的 IP 段" || tone != feiqToneMute {
		t.Fatalf("disabled card status = (%q, %v), want 未启用 · 共用好友与网段的 IP 段/mute", text, tone)
	}

	text, tone = feiqCardStatus(feiq.Status{Enabled: true, Running: true, Port: 1425, PeerCount: 3, OnlineCount: 1})
	if tone != feiqToneOn {
		t.Fatalf("running tone = %v, want on", tone)
	}
	for _, want := range []string{"运行中", "本机端口 1425", "在线 1/3"} {
		if !strings.Contains(text, want) {
			t.Errorf("running card status %q missing %q", text, want)
		}
	}

	text, tone = feiqCardStatus(feiq.Status{Enabled: true, LastError: "监听端口 1425 失败：端口已被占用"})
	if tone != feiqToneError || !strings.Contains(text, "端口已被占用") {
		t.Fatalf("failed card status = (%q, %v), want error text/danger tone", text, tone)
	}

	// Long errors are truncated so they cannot run into the 配置… button.
	text, tone = feiqCardStatus(feiq.Status{Enabled: true, LastError: strings.Repeat("错", 80)})
	if tone != feiqToneError || !strings.HasSuffix(text, "…") || len([]rune(text)) != 47 {
		t.Fatalf("long error card status = %q (runes=%d, tone=%v), want 46 runes + ellipsis", text, len([]rune(text)), tone)
	}

	// Enabled but not yet running and no error recorded: a quiet neutral line.
	if text, tone := feiqCardStatus(feiq.Status{Enabled: true}); tone != feiqToneMute || !strings.Contains(text, "已启用") {
		t.Fatalf("enabled-not-running card status = (%q, %v), want neutral 已启用 line", text, tone)
	}
}

func TestFeiqDialogStatus(t *testing.T) {
	running := feiq.Status{Enabled: true, Running: true, Port: 1425, PeerCount: 4, OnlineCount: 2}
	text, tone := feiqDialogStatus(running, "")
	if tone != feiqToneOn {
		t.Fatalf("running dialog tone = %v, want on", tone)
	}
	for _, want := range []string{"运行中", "监听端口 1425", "在线 2/4"} {
		if !strings.Contains(text, want) {
			t.Errorf("running dialog status %q missing %q", text, want)
		}
	}

	// A failed save wins over the live state, is folded to one line and keeps
	// the full engine message.
	text, tone = feiqDialogStatus(running, " 端口 1425 已被占用。\n请先退出飞秋程序后再试。 ")
	if tone != feiqToneError || strings.ContainsAny(text, "\r\n\t") || !strings.Contains(text, "端口 1425 已被占用。") || !strings.Contains(text, "请先退出飞秋程序后再试。") {
		t.Fatalf("save error status = (%q, %v), want single-line error with the full message", text, tone)
	}

	// Opening with a failed start already shows LastError inline.
	text, tone = feiqDialogStatus(feiq.Status{Enabled: true, LastError: "飞秋兼容启动失败：端口被占用"}, "")
	if tone != feiqToneError || !strings.Contains(text, "端口被占用") {
		t.Fatalf("initial failed status = (%q, %v), want LastError/danger", text, tone)
	}

	text, tone = feiqDialogStatus(feiq.Status{}, "")
	if tone != feiqToneMute || !strings.Contains(text, "未启用") {
		t.Fatalf("disabled dialog status = (%q, %v), want 未启用/mute", text, tone)
	}
	if _, tone := feiqDialogStatus(feiq.Status{Enabled: true}, ""); tone != feiqToneMute {
		t.Fatalf("enabled-not-running dialog tone = %v, want mute", tone)
	}
}

func TestFeiqDigits(t *testing.T) {
	for _, tc := range []struct {
		in   string
		max  int
		want string
	}{
		{"1425", 5, "1425"},
		{" 12a3b456789 ", 5, "12345"},
		{"abc", 5, ""},
		{"", 5, ""},
		{"0001", 5, "0001"},
		{"123", 2, "12"},
		{"123", 0, ""},
	} {
		if got := feiqDigits(tc.in, tc.max); got != tc.want {
			t.Errorf("feiqDigits(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
		}
	}
}

func TestFeiqSettingsCardGeometry(t *testing.T) {
	card := feiqSettingsCardRect()
	portCard := settingsPortCardRect()
	// The 默认端口 error line is drawn at portCard.Bottom()+8 with height 22.
	portErrBottom := portCard.Y + portCard.Height + 8 + 22
	btn := feiqSettingsConfigRect()

	if card.X != settingsContentX || card.Width != settingsContentW {
		t.Fatalf("feiq card %+v is not in the settings content column", card)
	}
	if card.Y <= portErrBottom {
		t.Fatalf("feiq card %+v overlaps the port error row ending at y=%d", card, portErrBottom)
	}
	if card.Y+card.Height >= settingsFooterY {
		t.Fatalf("feiq card %+v overlaps the footer rule at y=%d", card, settingsFooterY)
	}
	if card.Y+card.Height > settingsClientH {
		t.Fatalf("feiq card %+v overflows the settings client", card)
	}
	if btn.Width <= 0 || btn.Height <= 0 {
		t.Fatalf("config button has empty bounds: %+v", btn)
	}
	if btn.X < card.X || btn.Y < card.Y || btn.X+btn.Width > card.X+card.Width || btn.Y+btn.Height > card.Y+card.Height {
		t.Fatalf("config button %+v lies outside the feiq card %+v", btn, card)
	}
	// Leave room for the status line between the left padding and the button.
	if btn.X <= card.X+22+60 {
		t.Fatalf("config button %+v leaves no status text room", btn)
	}
}

func TestFeiqDialogGeometry(t *testing.T) {
	client := walk.Rectangle{X: 0, Y: 0, Width: feiqDialogClientW, Height: feiqDialogClientH}
	main := feiqDialogMainCardRect()
	status := feiqDialogStatusRect()
	hit, sw := feiqDialogToggleRects()
	field, edit := feiqDialogPortRects()
	cancel, save := feiqDialogFooterButtons()

	for name, r := range map[string]walk.Rectangle{
		"main card":     main,
		"status row":    status,
		"toggle hit":    hit,
		"toggle switch": sw,
		"port field":    field,
		"port edit":     edit,
		"cancel":        cancel,
		"save":          save,
	} {
		if r.Width <= 0 || r.Height <= 0 {
			t.Fatalf("%s has empty bounds: %+v", name, r)
		}
		if r.X < 0 || r.Y < 0 || r.X+r.Width > client.Width || r.Y+r.Height > client.Height {
			t.Fatalf("%s %+v lies outside the dialog client %+v", name, r, client)
		}
	}

	if main.Y+main.Height >= feiqDialogNotesY {
		t.Fatalf("main card %+v overlaps the three notes lines starting at y=%d", main, feiqDialogNotesY)
	}
	if status.Y < feiqDialogNotesY+3*18 {
		t.Fatalf("status row %+v overlaps the three notes lines", status)
	}
	if status.Y+status.Height >= feiqDialogFooterRuleY() {
		t.Fatalf("status row %+v overlaps the footer rule at y=%d", status, feiqDialogFooterRuleY())
	}
	if feiqDialogFooterRuleY() >= save.Y {
		t.Fatalf("footer rule y=%d overlaps footer buttons at y=%d", feiqDialogFooterRuleY(), save.Y)
	}
	if cancel.Y != save.Y || cancel.Height != save.Height || cancel.X+cancel.Width >= save.X {
		t.Fatalf("footer buttons overlap or misalign: cancel=%+v save=%+v", cancel, save)
	}
	if save.X+save.Width != feiqDialogClientW-feiqDialogPad {
		t.Fatalf("save button %+v is not right-aligned to the content padding", save)
	}

	// The toggle row hit target covers the painted switch and stops above the
	// hairline at card.Y+68.
	if hit.X < main.X || hit.Y < main.Y || hit.X+hit.Width > main.X+main.Width {
		t.Fatalf("toggle hit %+v overflows the main card %+v", hit, main)
	}
	if hit.Y+hit.Height > main.Y+68 {
		t.Fatalf("toggle hit %+v extends past the hairline at y=%d", hit, main.Y+68)
	}
	if sw.X < main.X || sw.Y < main.Y || sw.X+sw.Width > main.X+main.Width || sw.Y+sw.Height > main.Y+68 {
		t.Fatalf("toggle switch %+v overflows the enable row of %+v", sw, main)
	}
	if hit.X > sw.X || hit.X+hit.Width < sw.X+sw.Width || hit.Y > sw.Y || hit.Y+hit.Height < sw.Y+sw.Height {
		t.Fatalf("toggle switch %+v is not inside the row hit target %+v", sw, hit)
	}

	// Port plate + edit sit inside the main card, below the hairline.
	if field.X < main.X || field.Y <= main.Y+68 || field.X+field.Width > main.X+main.Width || field.Y+field.Height > main.Y+main.Height {
		t.Fatalf("port field %+v is not inside the lower half of %+v", field, main)
	}
	if edit.X < field.X || edit.Y < field.Y || edit.X+edit.Width > field.X+field.Width || edit.Y+edit.Height > field.Y+field.Height {
		t.Fatalf("native port edit %+v lies outside its plate %+v", edit, field)
	}
	if edit.Height < 22 {
		t.Fatalf("native port edit is too short for IME input: %+v", edit)
	}
	// The port field must not collide with the label/help text column.
	if field.X < main.X+22+150 {
		t.Fatalf("port field %+v crowds the left label column", field)
	}
}

func TestFeiqSettingsWithoutEngineIsNoop(t *testing.T) {
	var a App
	// Neither entry point may panic when the optional engine is not wired.
	a.paintFeiqCompatSettingsCard(nil, nil)
	a.showFeiqCompatDialog(nil)
}
