package feiq

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"qingchat/internal/model"
)

// FeiQ image transfer (SENDIMAGE 0xC0 / per-chunk ack 0xC1).
//
// Wire format captured from FeiQ 3.0.0.x:
//
//	extra = "<id>|<total>|<offset>|<chunks>|<index>|<chunkLen>|0|<code>|0|<flags>#\x00<data>"
//
// id is 8 hex chars, index is 1-based, chunks are 512 bytes by default, code 2
// is a JPEG payload and code 1 is FeiQ's private "LZW!" container. The receiver
// acknowledges every chunk with 0xC1 "<id>|<index>#"; the sender retries
// unacknowledged chunks on a timer. FeiQ announces an image first with a
// SENDMSG whose text is the placeholder "/~#><id><B~".
const (
	imageCodeLZW        = 1
	imageCodeJPEG       = 2
	maxImageTotalBytes  = 32 * 1024 * 1024
	maxImageChunks      = 65536
	maxImageChunkBytes  = 64 * 1024
	imageAssemblyTTL    = 2 * time.Minute
	imageDoneTTL        = 10 * time.Minute
	imageIDMaxHexDigits = 16
)

type imagePart struct {
	offset int
	data   []byte
}

type incomingImage struct {
	id        string
	peerIP    string
	total     int
	chunks    int
	code      int
	parts     map[int]imagePart
	createdAt time.Time
}

type completedImage struct {
	peerIP string
	id     string
	code   int
	data   []byte
	when   time.Time
}

type imageFragment struct {
	id       string
	total    int
	offset   int
	chunks   int
	index    int
	chunkLen int
	code     int
	data     []byte
}

type imageAck struct {
	id    string
	index int
	ok    bool
}

func isHexID(s string) bool {
	if s == "" || len(s) > imageIDMaxHexDigits {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func parseNonNegativeInt(s string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// parseImageFragment decodes one SENDIMAGE datagram. The header sits before the
// first NUL (parsePacket stores it in ExtraMain, including the trailing '#')
// and the raw chunk bytes follow immediately after that NUL (ExtraExtRaw).
func parseImageFragment(pkt *packet) (imageFragment, bool) {
	var f imageFragment
	if pkt == nil {
		return f, false
	}
	header := pkt.ExtraMain
	hash := strings.IndexByte(header, '#')
	if hash <= 0 {
		return f, false
	}
	fields := strings.Split(header[:hash], "|")
	if len(fields) < 6 {
		return f, false
	}
	id := strings.ToLower(strings.TrimSpace(fields[0]))
	if !isHexID(id) {
		return f, false
	}
	total, ok1 := parseNonNegativeInt(fields[1])
	offset, ok2 := parseNonNegativeInt(fields[2])
	chunks, ok3 := parseNonNegativeInt(fields[3])
	index, ok4 := parseNonNegativeInt(fields[4])
	chunkLen, ok5 := parseNonNegativeInt(fields[5])
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		return f, false
	}
	code := 0
	if len(fields) >= 8 && strings.TrimSpace(fields[7]) != "" {
		c, ok := parseNonNegativeInt(fields[7])
		if !ok {
			return f, false
		}
		code = c
	}
	if total <= 0 || total > maxImageTotalBytes {
		return f, false
	}
	if chunks <= 0 || chunks > maxImageChunks {
		return f, false
	}
	if index < 1 || index > chunks {
		return f, false
	}
	if offset < 0 || offset >= total {
		return f, false
	}
	if chunkLen <= 0 || chunkLen > maxImageChunkBytes {
		return f, false
	}
	if offset+chunkLen > total {
		return f, false
	}
	data := pkt.ExtraExtRaw
	if len(data) < chunkLen {
		return f, false
	}
	return imageFragment{
		id:       id,
		total:    total,
		offset:   offset,
		chunks:   chunks,
		index:    index,
		chunkLen: chunkLen,
		code:     code,
		data:     append([]byte(nil), data[:chunkLen]...),
	}, true
}

// handleImageFragmentLocked collects one image chunk. Every valid chunk gets an
// ack (even duplicates, so the sender stops retrying); once all chunks arrived
// the assembled image is returned for saving outside the lock.
func (e *Engine) handleImageFragmentLocked(pkt *packet, srcIP string, now time.Time) (*completedImage, imageAck) {
	f, ok := parseImageFragment(pkt)
	if !ok {
		return nil, imageAck{}
	}
	ack := imageAck{id: f.id, index: f.index, ok: true}
	key := srcIP + "|" + f.id
	if _, done := e.imagesDone[key]; done {
		return nil, ack
	}
	img := e.images[key]
	if img == nil {
		img = &incomingImage{
			id:        f.id,
			peerIP:    srcIP,
			total:     f.total,
			chunks:    f.chunks,
			code:      f.code,
			parts:     make(map[int]imagePart, f.chunks),
			createdAt: now,
		}
		e.images[key] = img
	}
	if img.total != f.total || img.chunks != f.chunks || img.code != f.code {
		return nil, ack
	}
	if _, dup := img.parts[f.index]; !dup {
		img.parts[f.index] = imagePart{offset: f.offset, data: f.data}
	}
	if len(img.parts) != img.chunks {
		return nil, ack
	}
	data, okAssemble := assembleImageParts(img)
	delete(e.images, key)
	if !okAssemble {
		e.log.Warn("feiq compat: dropping malformed image", "id", f.id)
		return nil, ack
	}
	e.imagesDone[key] = now
	return &completedImage{peerIP: srcIP, id: f.id, code: f.code, data: data, when: now}, ack
}

func assembleImageParts(img *incomingImage) ([]byte, bool) {
	if img == nil || img.total <= 0 {
		return nil, false
	}
	parts := make([]imagePart, 0, len(img.parts))
	for _, p := range img.parts {
		parts = append(parts, p)
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].offset < parts[j].offset })
	out := make([]byte, 0, img.total)
	for _, p := range parts {
		if p.offset != len(out) || p.offset+len(p.data) > img.total {
			return nil, false
		}
		out = append(out, p.data...)
	}
	if len(out) != img.total {
		return nil, false
	}
	return out, true
}

func (e *Engine) buildImageAckLocked(id string, index int) []byte {
	pkt := e.buildPacketLocked(CmdSendImageData, []byte(fmt.Sprintf("%s|%d#", id, index)))
	return append(pkt, 0)
}

// imageSaveDir returns XChat's configured download directory when known so
// received FeiQ images/screenshots land next to ordinary received files. It
// falls back to the adapter's private images dir only when no provider is
// configured or the directory is blank.
func (e *Engine) imageSaveDir() string {
	if e.autoAcceptFiles != nil {
		if _, dir := e.autoAcceptFiles(); strings.TrimSpace(dir) != "" {
			return strings.TrimSpace(dir)
		}
	}
	return e.imagesDir
}

// finishIncomingImage writes an assembled image into XChat's download
// directory (or the adapter's private images dir as a fallback) and records it
// as a completed incoming file message so it appears in the conversation and
// can be opened from the file card.
func (e *Engine) finishIncomingImage(ci *completedImage) {
	if ci == nil || len(ci.data) == 0 {
		return
	}
	dir := e.imageSaveDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		e.log.Warn("feiq compat: create image dir failed", "dir", dir, "err", err)
		return
	}
	ext := ".jpg"
	payload := ci.data
	if ci.code == imageCodeLZW {
		// FeiQ's private LZW! container is decoded to PNG so the received
		// picture shows an inline preview and opens in any image viewer.
		// Containers we cannot decode are kept raw instead of losing data.
		pngData, derr := lzwContainerToPNG(ci.data)
		if derr == nil {
			payload = pngData
			ext = ".png"
		} else {
			e.log.Warn("feiq compat: decode LZW image failed; saving raw container", "id", ci.id, "err", derr)
			ext = ".lzw"
		}
	}
	base := fmt.Sprintf("飞秋图片_%s_%s%s", ci.when.Format("20060102_150405"), ci.id, ext)
	e.fsMu.Lock()
	dest, err := reserveUniquePath(dir, base)
	e.fsMu.Unlock()
	if err != nil {
		e.log.Warn("feiq compat: reserve image path failed", "err", err)
		return
	}
	if werr := os.WriteFile(dest, payload, 0o644); werr != nil {
		_ = os.Remove(dest)
		e.log.Warn("feiq compat: save image failed", "err", werr)
		return
	}
	peerID := peerIDForIP(ci.peerIP)
	name := filepath.Base(dest)
	size := int64(len(payload))
	e.mu.Lock()
	sm := &storedMessage{
		ChatMessage: model.ChatMessage{
			ID:        e.newMsgIDLocked(),
			PeerID:    peerID,
			SenderID:  peerID,
			Direction: model.DirectionIn,
			Kind:      model.KindFile,
			Timestamp: ci.when.UnixMilli(),
			File: &model.FileInfo{
				Name:      name,
				Size:      size,
				Bytes:     size,
				Status:    model.FileDone,
				SavedPath: dest,
			},
		},
	}
	e.msgs = append(e.msgs, sm)
	e.msgIndex[sm.ID] = sm
	e.saveHistoryLocked()
	e.signal()
	e.mu.Unlock()
}

// sweepExpiredImagesLocked drops incomplete image assemblies and old completed
// ids. Caller holds e.mu.
func (e *Engine) sweepExpiredImagesLocked(now time.Time) {
	for k, img := range e.images {
		if now.Sub(img.createdAt) > imageAssemblyTTL {
			delete(e.images, k)
		}
	}
	for k, ts := range e.imagesDone {
		if now.Sub(ts) > imageDoneTTL {
			delete(e.imagesDone, k)
		}
	}
}

// migrateLegacyImages moves completed FeiQ images left in the adapter's
// private images dir into XChat's download dir and rewrites their history
// SavedPath, so received files and images share one folder. It is a no-op
// when no download dir is configured, the dirs are the same, or the images
// dir is missing/empty. A failing file simply stays in place.
func (e *Engine) migrateLegacyImages() {
	downloadDir := strings.TrimSpace(e.imageSaveDir())
	if downloadDir == "" || sameCleanPath(downloadDir, e.imagesDir) {
		return
	}
	entries, err := os.ReadDir(e.imagesDir)
	if err != nil {
		return
	}
	absDownload, err := filepath.Abs(downloadDir)
	if err != nil {
		return
	}
	if err := os.MkdirAll(absDownload, 0o755); err != nil {
		return
	}
	moved := make(map[string]string, len(entries))
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		oldPath := filepath.Join(e.imagesDir, ent.Name())
		absOld, err := filepath.Abs(oldPath)
		if err != nil {
			continue
		}
		dest, err := moveFileUnique(absOld, absDownload, ent.Name())
		if err != nil {
			e.log.Warn("feiq compat: migrate legacy image failed", "src", absOld, "err", err)
			continue
		}
		moved[absOld] = dest
	}
	if len(moved) == 0 {
		return
	}
	e.mu.Lock()
	changed := false
	for _, sm := range e.msgs {
		if sm.File == nil || sm.File.SavedPath == "" {
			continue
		}
		abs, err := filepath.Abs(sm.File.SavedPath)
		if err != nil {
			continue
		}
		if dest, ok := moved[abs]; ok {
			sm.File.SavedPath = dest
			sm.File.Name = filepath.Base(dest)
			changed = true
		}
	}
	if changed {
		e.saveHistoryLocked()
	}
	e.mu.Unlock()
	if rest, err := os.ReadDir(e.imagesDir); err == nil && len(rest) == 0 {
		_ = os.Remove(e.imagesDir)
	}
}

// migrateLegacyLZWImages upgrades completed LZW! images saved raw by older
// builds: each history entry that still points at a .lzw container is decoded
// to a PNG beside it, the history record is rewritten to the PNG (so the card
// shows an inline preview and opens normally) and the inert .lzw container is
// removed. Containers that fail to decode are left untouched.
func (e *Engine) migrateLegacyLZWImages() {
	e.mu.Lock()
	var todo []*storedMessage
	for _, sm := range e.msgs {
		if sm.File == nil || sm.File.Status != model.FileDone || sm.File.SavedPath == "" {
			continue
		}
		if !strings.EqualFold(filepath.Ext(sm.File.SavedPath), ".lzw") {
			continue
		}
		todo = append(todo, sm)
	}
	e.mu.Unlock()
	for _, sm := range todo {
		oldPath := sm.File.SavedPath
		data, err := os.ReadFile(oldPath)
		if err != nil {
			continue
		}
		pngData, err := lzwContainerToPNG(data)
		if err != nil {
			e.log.Warn("feiq compat: legacy LZW image decode failed", "path", oldPath, "err", err)
			continue
		}
		dir := filepath.Dir(oldPath)
		base := strings.TrimSuffix(filepath.Base(oldPath), filepath.Ext(oldPath)) + ".png"
		e.fsMu.Lock()
		dest, err := reserveUniquePath(dir, base)
		e.fsMu.Unlock()
		if err != nil {
			continue
		}
		if err := os.WriteFile(dest, pngData, 0o644); err != nil {
			_ = os.Remove(dest)
			e.log.Warn("feiq compat: write decoded legacy LZW image failed", "dst", dest, "err", err)
			continue
		}
		e.mu.Lock()
		sm.File.SavedPath = dest
		sm.File.Name = filepath.Base(dest)
		sm.File.Size = int64(len(pngData))
		sm.File.Bytes = int64(len(pngData))
		e.saveHistoryLocked()
		e.mu.Unlock()
		_ = os.Remove(oldPath)
		e.log.Info("feiq compat: decoded legacy LZW image to PNG", "src", oldPath, "dst", dest)
	}
}

func sameCleanPath(a, b string) bool {
	ca, errA := filepath.Abs(a)
	cb, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return strings.EqualFold(filepath.Clean(ca), filepath.Clean(cb))
}

// moveFileUnique moves src into dir under a fresh sanitised name. It never
// overwrites an existing file and falls back to copy+remove across volumes.
func moveFileUnique(src, dir, name string) (string, error) {
	dest, err := reserveUniquePath(dir, name)
	if err != nil {
		return "", err
	}
	if err := os.Rename(src, dest); err != nil {
		in, oerr := os.Open(src)
		if oerr != nil {
			_ = os.Remove(dest)
			return "", oerr
		}
		out, cerr := os.OpenFile(dest, os.O_WRONLY|os.O_TRUNC, 0o644)
		if cerr != nil {
			_ = in.Close()
			_ = os.Remove(dest)
			return "", cerr
		}
		_, cpErr := io.Copy(out, in)
		_ = in.Close()
		if closeErr := out.Close(); cpErr == nil {
			cpErr = closeErr
		}
		if cpErr != nil {
			_ = os.Remove(dest)
			return "", cpErr
		}
		if rmErr := os.Remove(src); rmErr != nil {
			_ = os.Remove(dest)
			return "", rmErr
		}
	}
	return dest, nil
}
