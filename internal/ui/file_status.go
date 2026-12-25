package ui

import (
	"fmt"

	"github.com/lxn/walk"

	"qingchat/internal/model"
)

type fileStatusUI struct {
	Text         string
	Color        walk.Color
	ShowProgress bool
	Progress     float64
	Clickable    bool
	Action       string // open_file, accept, retry_out, retry_in
	// LinkText is a trailing blue action link (completed files only): clicking
	// anywhere on the card opens the file, clicking only the link opens the
	// containing folder in Explorer.
	LinkText   string
	LinkAction string
}

func percentOf(done, total int64) int {
	if total <= 0 {
		if done > 0 {
			return 100
		}
		return 0
	}
	p := done * 100 / total
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	return int(p)
}

func progressRatio(done, total int64) float64 {
	if total <= 0 {
		return 0
	}
	r := float64(done) / float64(total)
	if r < 0 {
		r = 0
	}
	if r > 1 {
		r = 1
	}
	return r
}

// fileStatus calculates the human-readable status, colour, progress and click
// action for a file message card. Failure copy stays in plain user language;
// the underlying diagnostics (hash mismatch, network errors, …) remain in the
// service log only.
func (a *App) fileStatus(m *model.ChatMessage) fileStatusUI {
	f := m.File
	if f == nil {
		return fileStatusUI{Text: "文件信息缺失", Color: colTextSub}
	}
	online := false
	if p, ok := a.peerByID[m.PeerID]; ok {
		online = p.Online
	}
	if m.Direction == model.DirectionOut {
		switch f.Status {
		case model.FilePreparing:
			return fileStatusUI{Text: "正在准备文件…", Color: colTextSub}
		case model.FileWaiting:
			if online {
				return fileStatusUI{Text: "等待发送…", Color: colTextSub}
			}
			return fileStatusUI{Text: "对方上线后自动发送", Color: colTextSub}
		case model.FileOffering:
			return fileStatusUI{Text: "等待对方接收…", Color: colTextSub}
		case model.FileTransferring:
			return fileStatusUI{Text: fmt.Sprintf("正在发送 %d%%", percentOf(f.Bytes, f.Size)), Color: colText, ShowProgress: true, Progress: progressRatio(f.Bytes, f.Size)}
		case model.FileVerifying:
			return fileStatusUI{Text: "已发出，等待对方确认…", Color: colTextSub}
		case model.FileDone:
			return fileStatusUI{Text: "已发送", Color: colTextMute, Clickable: true, Action: "open_file", LinkText: "点击打开文件位置", LinkAction: "open_location"}
		case model.FileFailed:
			return fileStatusUI{Text: "发送失败，点击重试", Color: colDanger, Clickable: true, Action: "retry_out"}
		case model.FileCancelled:
			return fileStatusUI{Text: "已取消，点击重试", Color: colTextSub, Clickable: true, Action: "retry_out"}
		default:
			return fileStatusUI{Text: "等待发送…", Color: colTextSub}
		}
	}
	// Incoming.
	switch f.Status {
	case model.FilePendingAccept:
		return fileStatusUI{Text: "点击接收文件", Color: colAccentText, Clickable: true, Action: "accept"}
	case model.FileAccepted:
		return fileStatusUI{Text: "正在准备接收…", Color: colTextSub}
	case model.FileWaitingData:
		if f.Bytes > 0 && f.Size > 0 {
			return fileStatusUI{
				Text:         fmt.Sprintf("已接收 %d%%，等待继续传输", percentOf(f.Bytes, f.Size)),
				Color:        colWarning,
				ShowProgress: true,
				Progress:     progressRatio(f.Bytes, f.Size),
			}
		}
		return fileStatusUI{Text: "等待对方发送…", Color: colTextSub}
	case model.FileReceiving:
		return fileStatusUI{Text: fmt.Sprintf("正在接收 %d%%", percentOf(f.Bytes, f.Size)), Color: colText, ShowProgress: true, Progress: progressRatio(f.Bytes, f.Size)}
	case model.FileDone:
		return fileStatusUI{Text: "已接收", Color: colTextMute, Clickable: true, Action: "open_file", LinkText: "点击打开文件位置", LinkAction: "open_location"}
	case model.FileFailed:
		return fileStatusUI{Text: "接收失败，点击重试", Color: colDanger, Clickable: true, Action: "retry_in"}
	case model.FileCancelled:
		return fileStatusUI{Text: "已取消，点击重试", Color: colTextSub, Clickable: true, Action: "retry_in"}
	default:
		return fileStatusUI{Text: "等待接收…", Color: colTextSub}
	}
}
