package feiq

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"qingchat/internal/model"
)

// --- text ------------------------------------------------------------------

// SendText sends one text message to the FeiQ peer peerID ("feiq:<IPv4>") with
// SENDMSG|SENDCHECKOPT. The peer must be covered by the shared 「好友与网段」
// targets. The message is persisted as pending before the packet leaves; a
// RECVMSG ACK from the same peer marks it delivered, otherwise the housekeeping
// loop retransmits the same packet number a few times and then marks it failed.
func (e *Engine) SendText(peerID, text string) (*model.ChatMessage, error) {
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("消息内容不能为空")
	}
	ip, ok := peerIPFromID(peerID)
	if !ok {
		return nil, errors.New("飞秋对端无效")
	}
	peerID = PeerIDPrefix + ip
	extra := encodeOutbound(text)
	if len(extra) > e.maxTextBytes {
		return nil, fmt.Errorf("消息内容过长（%d 字节，上限 %d 字节）", len(extra), e.maxTextBytes)
	}
	e.opMu.Lock()
	defer e.opMu.Unlock()

	e.mu.Lock()
	if !e.running || !e.cfg.Enabled {
		e.mu.Unlock()
		return nil, errors.New("飞秋兼容服务未启动")
	}
	target, allowed := e.targets[ip]
	if !allowed {
		e.mu.Unlock()
		return nil, errors.New("该飞秋用户不在好友与网段中，无法发送")
	}
	now := time.Now()
	msgID := e.newMsgIDLocked()
	pktNo := e.nextPacketNoLocked()
	sm := &storedMessage{
		ChatMessage: model.ChatMessage{
			ID:        msgID,
			PeerID:    peerID,
			SenderID:  selfID,
			Direction: model.DirectionOut,
			Kind:      model.KindText,
			Text:      text,
			Timestamp: now.UnixMilli(),
			Status:    model.TextPending,
		},
		PacketNo: pktNo,
	}
	e.msgs = append(e.msgs, sm)
	e.msgIndex[msgID] = sm
	var delay time.Duration
	if len(e.textRetryDelays) > 0 {
		delay = e.textRetryDelays[0]
	}
	e.pending[msgID] = &pendingText{msgID: msgID, packetNo: pktNo, peerIP: ip, nextAt: now.Add(delay)}
	pkt := buildPacket(BuildVersionField(e.mac), pktNo, e.nickname, e.host, CmdSendMsg|OptSendCheck, extra)
	conn, dst := e.udp, target.udp
	e.saveHistoryLocked()
	e.signal()
	e.mu.Unlock()

	if err := writeUDP(conn, dst, pkt); err != nil {
		e.mu.Lock()
		if p, ok := e.pending[msgID]; ok && p.packetNo == pktNo {
			delete(e.pending, msgID)
		}
		if cur := e.msgIndex[msgID]; cur != nil && cur.Status == model.TextPending {
			cur.Status = model.TextFailed
		}
		e.saveHistoryLocked()
		e.signal()
		e.mu.Unlock()
		return nil, fmt.Errorf("发送失败：%w", err)
	}
	return sm.public(), nil
}

// --- outgoing files --------------------------------------------------------

// SendFiles validates every path up front (directories and non-regular files
// are rejected before anything is created), then creates one outgoing file
// message per path and sends one SENDMSG|SENDCHECKOPT|FILEATTACHOPT offer per
// file to the peer peerID (which must be covered by the shared 「好友与网段」
// targets). Only the registered original file can later be pulled over TCP.
func (e *Engine) SendFiles(peerID string, paths []string) ([]*model.ChatMessage, error) {
	if len(paths) == 0 {
		return nil, errors.New("未选择要发送的文件")
	}
	ip, ok := peerIPFromID(peerID)
	if !ok {
		return nil, errors.New("飞秋对端无效")
	}
	peerID = PeerIDPrefix + ip
	type candidate struct {
		path     string
		name     string
		size     int64
		mtimeMs  int64 // model.FileInfo.ModTime convention: milliseconds
		mtimeSec int64 // IPMsg wire convention: seconds since epoch
	}
	cands := make([]candidate, 0, len(paths))
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			return nil, errors.New("文件路径为空")
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, fmt.Errorf("无法解析文件路径 %q：%v", raw, err)
		}
		fi, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("无法读取文件 %q：%v", filepath.Base(abs), err)
		}
		base := filepath.Base(abs)
		if fi.IsDir() {
			return nil, fmt.Errorf("暂不支持发送文件夹：%s", base)
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("仅支持发送普通文件：%s", base)
		}
		// Report permission errors before creating any message.
		f, oerr := os.Open(abs)
		if oerr != nil {
			return nil, fmt.Errorf("无法读取文件 %q：%v", base, oerr)
		}
		_ = f.Close()
		cands = append(cands, candidate{
			path: abs, name: base, size: fi.Size(),
			mtimeMs: fi.ModTime().UnixMilli(), mtimeSec: fi.ModTime().Unix(),
		})
	}

	e.opMu.Lock()
	defer e.opMu.Unlock()
	e.mu.Lock()
	if !e.running || !e.cfg.Enabled {
		e.mu.Unlock()
		return nil, errors.New("飞秋兼容服务未启动")
	}
	target, allowed := e.targets[ip]
	if !allowed {
		e.mu.Unlock()
		return nil, errors.New("该飞秋用户不在好友与网段中，无法发送")
	}
	now := time.Now()
	created := make([]*storedMessage, 0, len(cands))
	packets := make([][]byte, 0, len(cands))
	for _, c := range cands {
		sm := &storedMessage{
			ChatMessage: model.ChatMessage{
				ID:        e.newMsgIDLocked(),
				PeerID:    peerID,
				SenderID:  selfID,
				Direction: model.DirectionOut,
				Kind:      model.KindFile,
				Timestamp: now.UnixMilli(),
				File: &model.FileInfo{
					Name:       c.name,
					Size:       c.size,
					SourcePath: c.path,
					Status:     model.FileOffering,
					ModTime:    c.mtimeMs,
				},
			},
			FileID: "0",
		}
		pktNo := e.nextPacketNoLocked()
		sm.PacketNo = pktNo
		e.msgs = append(e.msgs, sm)
		e.msgIndex[sm.ID] = sm
		key := offerKey{packetNo: pktNo, fileID: "0"}
		e.offers[key] = &offer{
			msgID:     sm.ID,
			peerIP:    ip,
			packetNo:  pktNo,
			fileID:    "0",
			path:      c.path,
			size:      c.size,
			modTime:   c.mtimeSec,
			expiresAt: now.Add(e.offerTimeout),
		}
		packets = append(packets, buildPacket(BuildVersionField(e.mac), pktNo, e.nickname, e.host,
			CmdSendMsg|OptSendCheck|OptFileAttach, buildFileExtra(c.name, c.size, c.mtimeSec)))
		created = append(created, sm)
	}
	conn, dst := e.udp, target.udp
	e.saveHistoryLocked()
	e.signal()
	e.mu.Unlock()

	var firstErr error
	for i, pkt := range packets {
		werr := writeUDP(conn, dst, pkt)
		if werr == nil {
			continue
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("发送文件报价失败：%w", werr)
		}
		sm := created[i]
		e.mu.Lock()
		if sm != nil && sm.File != nil && sm.File.Status == model.FileOffering {
			sm.File.Status = model.FileFailed
			sm.File.Error = "发送失败：" + werr.Error()
			delete(e.offers, offerKey{packetNo: sm.PacketNo, fileID: "0"})
			e.saveHistoryLocked()
			e.signal()
		}
		e.mu.Unlock()
	}
	out := make([]*model.ChatMessage, 0, len(created))
	for _, sm := range created {
		out = append(out, sm.public())
	}
	if firstErr != nil {
		return out, firstErr
	}
	return out, nil
}

// RetryFile re-offers an outgoing file message that is in the failed state.
// It resets Bytes, re-reads the original local file, registers a fresh offer
// with a new packet number and sends a new offer SENDMSG to the target. It is
// never valid for incoming messages or for messages in other states.
func (e *Engine) RetryFile(msgID string) error {
	msgID = strings.TrimSpace(msgID)
	if msgID == "" {
		return errors.New("消息不存在")
	}
	e.opMu.Lock()
	defer e.opMu.Unlock()

	e.mu.Lock()
	if !e.running || !e.cfg.Enabled {
		e.mu.Unlock()
		return errors.New("飞秋兼容服务未启动")
	}
	sm := e.msgIndex[msgID]
	if sm == nil {
		e.mu.Unlock()
		return errors.New("消息不存在")
	}
	if sm.Kind != model.KindFile || sm.Direction != model.DirectionOut || sm.File == nil {
		e.mu.Unlock()
		return errors.New("只能重试发送失败的文件消息")
	}
	if sm.File.Status != model.FileFailed {
		e.mu.Unlock()
		return fmt.Errorf("当前状态无法重试（%s）", sm.File.Status)
	}
	if e.active[msgID] > 0 {
		e.mu.Unlock()
		return errors.New("文件正在传输中")
	}
	src := sm.File.SourcePath
	ip, ok := peerIPFromID(sm.PeerID)
	e.mu.Unlock()
	if !ok {
		return errors.New("对端地址无效，无法重试")
	}

	if strings.TrimSpace(src) == "" {
		return errors.New("找不到原始文件路径，无法重试")
	}
	fi, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("无法读取文件 %q：%v", filepath.Base(src), err)
	}
	base := filepath.Base(src)
	if fi.IsDir() {
		return fmt.Errorf("暂不支持发送文件夹：%s", base)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("仅支持发送普通文件：%s", base)
	}
	f, oerr := os.Open(src)
	if oerr != nil {
		return fmt.Errorf("无法读取文件 %q：%v", base, oerr)
	}
	_ = f.Close()
	size, mtimeMs, mtimeSec := fi.Size(), fi.ModTime().UnixMilli(), fi.ModTime().Unix()

	e.mu.Lock()
	if !e.running || e.msgIndex[msgID] != sm || sm.File.Status != model.FileFailed || e.active[msgID] > 0 {
		e.mu.Unlock()
		return errors.New("当前状态无法重试")
	}
	target, allowed := e.targets[ip]
	if !allowed {
		e.mu.Unlock()
		return errors.New("该飞秋用户不在好友与网段中，无法发送")
	}
	now := time.Now()
	pktNo := e.nextPacketNoLocked()
	sm.PacketNo = pktNo
	sm.FileID = "0"
	sm.File.Name = base
	sm.File.Size = size
	sm.File.ModTime = mtimeMs
	sm.File.Bytes = 0
	sm.File.Error = ""
	sm.File.SavedPath = ""
	sm.File.Status = model.FileOffering
	key := offerKey{packetNo: pktNo, fileID: "0"}
	e.offers[key] = &offer{
		msgID:     msgID,
		peerIP:    ip,
		packetNo:  pktNo,
		fileID:    "0",
		path:      src,
		size:      size,
		modTime:   mtimeSec,
		expiresAt: now.Add(e.offerTimeout),
	}
	pkt := buildPacket(BuildVersionField(e.mac), pktNo, e.nickname, e.host,
		CmdSendMsg|OptSendCheck|OptFileAttach, buildFileExtra(base, size, mtimeSec))
	conn, dst := e.udp, target.udp
	e.saveHistoryLocked()
	e.signal()
	e.mu.Unlock()

	if werr := writeUDP(conn, dst, pkt); werr != nil {
		e.mu.Lock()
		if cur := e.msgIndex[msgID]; cur == sm && cur.File != nil && cur.File.Status == model.FileOffering {
			cur.File.Status = model.FileFailed
			cur.File.Error = "发送失败：" + werr.Error()
			delete(e.offers, key)
			e.saveHistoryLocked()
			e.signal()
		}
		e.mu.Unlock()
		return fmt.Errorf("发送文件报价失败：%w", werr)
	}
	return nil
}

// --- inbound TCP: serving registered outgoing files -------------------------

// tcpLoop accepts inbound TCP connections. Connections whose remote IP is not
// in the shared 「好友与网段」 target set are closed immediately without reading
// a single byte.
func (e *Engine) tcpLoop(ctx context.Context, ln *net.TCPListener) {
	defer e.wg.Done()
	for {
		conn, err := ln.AcceptTCP()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
			continue
		}
		e.mu.Lock()
		accept := false
		var gen int
		if e.running && e.tcp == ln {
			if ra, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
				if v4 := ra.IP.To4(); v4 != nil {
					if _, allowed := e.targets[v4.String()]; allowed {
						e.conns[conn] = struct{}{}
						gen = e.gen
						e.wg.Add(1)
						accept = true
					}
				}
			}
		}
		e.mu.Unlock()
		if !accept {
			_ = conn.Close()
			continue
		}
		go e.serveTCPConn(ctx, gen, conn)
	}
}

type fileRequest struct {
	version  string
	user     string
	host     string
	pktNo    string
	cmd      uint32
	packetID string // canonical decimal
	fileID   string // canonical decimal
	offset   int64
	rawExtra string
}

type reqState int

const (
	reqNeedMore reqState = iota
	reqOK
	reqInvalid
)

// parseFileRequest parses a GETFILEDATA request from a TCP stream. The extra
// section is "packetID:fileID:offset" in hexadecimal and there is no trailing
// delimiter; a request is complete once three fields arrive. When lenient is
// true a missing offset field is accepted as zero (used at EOF/timeout).
// Anything that is not GETFILEDATA (including GETDIRFILES) is invalid: the
// server never sends directory data.
func parseFileRequest(buf []byte, lenient bool) (*fileRequest, reqState) {
	idx := make([]int, 0, 5)
	for i := 0; i < len(buf) && len(idx) < 5; i++ {
		if buf[i] == ':' {
			idx = append(idx, i)
		}
	}
	if len(idx) < 5 {
		return nil, reqNeedMore
	}
	version := string(buf[:idx[0]])
	pktNo := strings.TrimSpace(string(buf[idx[0]+1 : idx[1]]))
	user := string(buf[idx[1]+1 : idx[2]])
	host := string(buf[idx[2]+1 : idx[3]])
	cmdRaw := strings.TrimSpace(string(buf[idx[3]+1 : idx[4]]))
	if version == "" || pktNo == "" || cmdRaw == "" {
		return nil, reqInvalid
	}
	cmd64, err := strconv.ParseUint(cmdRaw, 10, 32)
	if err != nil {
		return nil, reqInvalid
	}
	cmd := uint32(cmd64)
	if cmd&0xFF != CmdGetFileData {
		return nil, reqInvalid
	}
	utf8Mode := cmd&OptUTF8 != 0
	decode := decodeInbound
	if utf8Mode {
		decode = decodeUTF8
	}
	raw := strings.TrimRight(string(buf[idx[4]+1:]), "\x00\r\n\t ")
	if raw == "" {
		return nil, reqNeedMore
	}
	fields := strings.Split(raw, ":")
	for _, f := range fields[:min(len(fields), 3)] {
		if strings.TrimSpace(f) == "" {
			if lenient && f == fields[len(fields)-1] {
				break
			}
			return nil, reqNeedMore
		}
	}
	if len(fields) < 3 {
		if !lenient {
			return nil, reqNeedMore
		}
	} else {
		for _, f := range fields[3:] {
			if strings.TrimSpace(f) != "" {
				return nil, reqInvalid
			}
		}
	}
	pid := parseHexID(fields[0])
	fid := parseHexID(fields[1])
	if pid == "" || fid == "" {
		return nil, reqInvalid
	}
	var offset int64
	if len(fields) >= 3 && strings.TrimSpace(fields[2]) != "" {
		v, oerr := parseHexInt(fields[2])
		if oerr != nil || v < 0 {
			return nil, reqInvalid
		}
		offset = v
	}
	return &fileRequest{
		version: version, user: decode([]byte(user)), host: decode([]byte(host)), pktNo: pktNo, cmd: cmd,
		packetID: pid, fileID: fid, offset: offset, rawExtra: raw,
	}, reqOK
}

// parseRawDecimalRequest interprets "packetID:fileID[:offset]" as decimal.
// It is only tried when the hexadecimal interpretation matches no offer, for
// interoperability with third-party IPMsg clients.
func parseRawDecimalRequest(raw string) (packetID, fileID string, offset int64, ok bool) {
	fields := strings.Split(strings.TrimSpace(strings.Trim(raw, "\x00\r\n\t ")), ":")
	if len(fields) < 2 {
		return "", "", 0, false
	}
	pid, e1 := strconv.ParseUint(strings.TrimSpace(fields[0]), 10, 63)
	fid, e2 := strconv.ParseUint(strings.TrimSpace(fields[1]), 10, 63)
	if e1 != nil || e2 != nil {
		return "", "", 0, false
	}
	if len(fields) >= 3 && strings.TrimSpace(fields[2]) != "" {
		v, e3 := strconv.ParseInt(strings.TrimSpace(fields[2]), 10, 64)
		if e3 != nil || v < 0 {
			return "", "", 0, false
		}
		offset = v
	}
	return strconv.FormatUint(pid, 10), strconv.FormatUint(fid, 10), offset, true
}

// readFileRequest reads from conn until a complete GETFILEDATA request has
// arrived (or the request timeout expires). No newline is required.
func (e *Engine) readFileRequest(conn *net.TCPConn) (*fileRequest, bool) {
	timeout := e.requestTimeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	buf := make([]byte, 0, 256)
	tmp := make([]byte, 1024)
	deadline := time.Now().Add(timeout)
	for {
		_ = conn.SetReadDeadline(deadline)
		n, err := conn.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			if len(buf) > 8192 {
				return nil, false
			}
			if req, st := parseFileRequest(buf, false); st == reqOK {
				return req, true
			} else if st == reqInvalid {
				return nil, false
			}
		}
		if err != nil {
			if len(buf) > 0 {
				if req, st := parseFileRequest(buf, true); st == reqOK {
					return req, true
				}
			}
			return nil, false
		}
	}
}

// testHookBeforeServe, when set by tests, runs just before an accepted TCP
// connection is read. It exists only for deterministic concurrency tests.
var testHookBeforeServe func()

// serveTCPConn handles one inbound connection from the target: read a
// GETFILEDATA request, look up the registered offer and stream raw bytes from
// the requested offset. Unknown offers, directories and other commands
// produce no data at all.
func (e *Engine) serveTCPConn(ctx context.Context, gen int, conn *net.TCPConn) {
	defer e.wg.Done()
	defer func() {
		_ = conn.Close()
		e.mu.Lock()
		delete(e.conns, conn)
		e.mu.Unlock()
	}()
	if testHookBeforeServe != nil {
		testHookBeforeServe()
	}
	req, ok := e.readFileRequest(conn)
	if !ok || req == nil {
		return
	}

	e.mu.Lock()
	if !e.running || gen != e.gen {
		e.mu.Unlock()
		return
	}
	ra, ok := conn.RemoteAddr().(*net.TCPAddr)
	if !ok {
		e.mu.Unlock()
		return
	}
	srcV4 := ra.IP.To4()
	if srcV4 == nil {
		e.mu.Unlock()
		return
	}
	srcIP := srcV4.String()
	if _, allowed := e.targets[srcIP]; !allowed {
		e.mu.Unlock()
		return
	}
	key := offerKey{packetNo: req.packetID, fileID: req.fileID}
	of := e.offers[key]
	offset := req.offset
	if of == nil {
		if pid, fid, off, ok := parseRawDecimalRequest(req.rawExtra); ok {
			altKey := offerKey{packetNo: pid, fileID: fid}
			if alt := e.offers[altKey]; alt != nil {
				key, of, offset = altKey, alt, off
			}
		}
	}
	if of == nil || of.peerIP != srcIP {
		e.mu.Unlock()
		return
	}
	sm := e.msgIndex[of.msgID]
	if sm == nil || sm.Kind != model.KindFile || sm.Direction != model.DirectionOut || sm.File == nil {
		delete(e.offers, key)
		e.mu.Unlock()
		return
	}
	switch sm.File.Status {
	case model.FileOffering, model.FileTransferring:
	default:
		delete(e.offers, key)
		e.mu.Unlock()
		return
	}
	// Only the registered original file is ever opened; the request cannot
	// name a path. It must still be a regular file of the offered size.
	f, err := os.Open(of.path)
	if err != nil {
		e.failOfferLocked(gen, key, of, "无法读取本地文件："+err.Error())
		e.mu.Unlock()
		return
	}
	fi, serr := f.Stat()
	if serr != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		e.failOfferLocked(gen, key, of, "本地文件已被移动或不是普通文件，请重新发送")
		e.mu.Unlock()
		return
	}
	size := of.size
	if fi.Size() != size {
		_ = f.Close()
		e.failOfferLocked(gen, key, of, "本地文件大小已变化，请重新发送")
		e.mu.Unlock()
		return
	}
	if offset < 0 || offset > size {
		_ = f.Close()
		e.mu.Unlock()
		return
	}
	if offset == size {
		_ = f.Close()
		if e.active[of.msgID] == 0 {
			sm.File.Status = model.FileDone
			sm.File.Bytes = size
			sm.File.Error = ""
			delete(e.offers, key)
			e.saveHistoryLocked()
			e.signal()
		}
		e.mu.Unlock()
		return
	}

	// Start streaming: status becomes transferring and the stream is counted
	// as active so DeleteConversation is refused while bytes move.
	sm.File.Status = model.FileTransferring
	if offset > 0 && sm.File.Bytes < offset {
		sm.File.Bytes = offset
	}
	sm.File.Error = ""
	e.active[of.msgID]++
	msgID := of.msgID
	e.signal()
	e.mu.Unlock()

	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		_ = f.Close()
		e.finishOutgoingServe(gen, msgID, key, offset, size, fmt.Errorf("定位本地文件失败：%w", err))
		return
	}
	idle := e.readIdleTimeout
	if idle <= 0 {
		idle = 30 * time.Second
	}
	buf := make([]byte, 64*1024)
	sent := offset
	var streamErr error
	for sent < size {
		want := int64(len(buf))
		if size-sent < want {
			want = size - sent
		}
		nr, rerr := f.Read(buf[:want])
		if nr > 0 {
			_ = conn.SetWriteDeadline(time.Now().Add(idle))
			if werr := writeAll(conn, buf[:nr]); werr != nil {
				streamErr = fmt.Errorf("发送中断：%w", werr)
				break
			}
			sent += int64(nr)
			e.updateOutgoingProgress(msgID, gen, sent)
		}
		if rerr != nil {
			if rerr == io.EOF && sent >= size {
				break
			}
			if rerr == io.EOF {
				streamErr = fmt.Errorf("本地文件读取提前结束（%d/%d 字节）", sent, size)
			} else {
				streamErr = fmt.Errorf("读取本地文件失败：%w", rerr)
			}
			break
		}
	}
	_ = f.Close()
	e.finishOutgoingServe(gen, msgID, key, sent, size, streamErr)
}

func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if n > 0 {
			b = b[n:]
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

// failOfferLocked marks the outgoing offer owning key as failed when its local
// file cannot be served. It never touches a done message or an active stream.
func (e *Engine) failOfferLocked(gen int, key offerKey, of *offer, reason string) {
	delete(e.offers, key)
	if gen != e.gen {
		return
	}
	sm := e.msgIndex[of.msgID]
	if sm == nil || sm.File == nil || sm.File.Status == model.FileDone {
		return
	}
	if e.active[of.msgID] > 0 {
		return
	}
	sm.File.Status = model.FileFailed
	sm.File.Error = reason
	e.saveHistoryLocked()
	e.signal()
}

func (e *Engine) updateOutgoingProgress(msgID string, gen int, sent int64) {
	now := time.Now()
	e.mu.Lock()
	if gen != e.gen {
		e.mu.Unlock()
		return
	}
	sm := e.msgIndex[msgID]
	if sm != nil && sm.File != nil {
		if sent > sm.File.Bytes {
			sm.File.Bytes = sent
		}
		if sm.File.Status == model.FileTransferring {
			e.dirtyProgress = true
			if now.Sub(e.lastProgressFlush) >= e.progressFlush {
				e.saveHistoryLocked()
				e.lastProgressFlush = now
				e.dirtyProgress = false
			}
		}
	}
	e.mu.Unlock()
	e.signal()
}

// finishOutgoingServe records the end of one served stream. Several streams
// for the same offer may coexist; the message is done when any of them
// transfers all bytes, and failed only once every stream has ended without
// completing.
func (e *Engine) finishOutgoingServe(gen int, msgID string, key offerKey, sent, size int64, streamErr error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if gen != e.gen {
		return // the network was stopped or the target changed; state already handled
	}
	if e.active[msgID] > 0 {
		e.active[msgID]--
		if e.active[msgID] <= 0 {
			delete(e.active, msgID)
		}
	}
	sm := e.msgIndex[msgID]
	if sm == nil || sm.File == nil {
		delete(e.offers, key)
		return
	}
	if sm.File.Status == model.FileDone {
		delete(e.offers, key)
		return
	}
	if streamErr == nil && sent >= size {
		sm.File.Status = model.FileDone
		sm.File.Bytes = size
		sm.File.Error = ""
		delete(e.offers, key)
		e.saveHistoryLocked()
		e.signal()
		return
	}
	if e.active[msgID] > 0 {
		// Another concurrent pull is still streaming; let it decide.
		return
	}
	if streamErr == nil {
		streamErr = fmt.Errorf("发送中断（%d/%d 字节）", sent, size)
	}
	if sent > sm.File.Bytes {
		sm.File.Bytes = sent
	}
	sm.File.Status = model.FileFailed
	sm.File.Error = streamErr.Error()
	delete(e.offers, key)
	e.saveHistoryLocked()
	e.signal()
}

// --- incoming files --------------------------------------------------------

// AcceptFile starts (or resumes) downloading one incoming file message into
// saveDir. It validates synchronously and returns; all byte movement happens
// asynchronously and is reported through Snapshot + Events. Partial data is
// kept in <DataDir>/feiq-compat/parts/<msgID>.part and reused as the resume
// offset on retry.
func (e *Engine) AcceptFile(msgID, saveDir string) error {
	msgID = strings.TrimSpace(msgID)
	if msgID == "" {
		return errors.New("消息不存在")
	}
	saveDir = strings.TrimSpace(saveDir)
	if saveDir == "" {
		return errors.New("保存目录不能为空")
	}
	e.opMu.Lock()
	defer e.opMu.Unlock()

	e.mu.Lock()
	if !e.running || !e.cfg.Enabled {
		e.mu.Unlock()
		return errors.New("飞秋兼容服务未启动")
	}
	sm := e.msgIndex[msgID]
	if sm == nil {
		e.mu.Unlock()
		return errors.New("消息不存在")
	}
	if sm.Kind != model.KindFile || sm.Direction != model.DirectionIn || sm.File == nil {
		e.mu.Unlock()
		return errors.New("该消息不是待接收的文件")
	}
	if err := incomingFileStateError(sm.File.Status); err != nil {
		e.mu.Unlock()
		return err
	}
	if strings.TrimSpace(sm.PacketNo) == "" || strings.TrimSpace(sm.FileID) == "" {
		e.mu.Unlock()
		return errors.New("文件信息缺失，无法接收")
	}
	if sm.File.Size < 0 {
		e.mu.Unlock()
		return errors.New("文件大小无效")
	}
	peerIP, ok := peerIPFromID(sm.PeerID)
	if !ok {
		e.mu.Unlock()
		return errors.New("对端地址无效，无法接收文件")
	}
	e.mu.Unlock()

	absSave, err := filepath.Abs(saveDir)
	if err != nil {
		return fmt.Errorf("保存目录无效：%w", err)
	}
	if fi, serr := os.Stat(absSave); serr == nil {
		if !fi.IsDir() {
			return errors.New("保存目录无效：路径不是文件夹")
		}
	} else if os.IsNotExist(serr) {
		if mkErr := os.MkdirAll(absSave, 0o755); mkErr != nil {
			return fmt.Errorf("无法创建保存目录：%w", mkErr)
		}
	} else {
		return fmt.Errorf("保存目录无效：%w", serr)
	}
	if err := os.MkdirAll(e.partsDir, 0o755); err != nil {
		return fmt.Errorf("无法创建临时目录：%w", err)
	}

	// opMu is held, so only a concurrent Stop/ApplyConfig could have changed
	// state, and those need opMu too; the snapshot above is still valid.
	e.mu.Lock()
	if !e.running || e.msgIndex[msgID] != sm || sm.File == nil || incomingFileStateError(sm.File.Status) != nil {
		e.mu.Unlock()
		return errors.New("文件状态已变化，请重试")
	}
	targetEntry, allowed := e.targets[peerIP]
	if !allowed {
		e.mu.Unlock()
		return errors.New("该飞秋用户不在好友与网段中，无法接收文件")
	}
	sm.File.Status = model.FileReceiving
	sm.File.Error = ""
	sm.File.SavedPath = ""
	e.active[msgID] = 1
	gen := e.gen
	transferCtx := e.transferCtx
	target := targetEntry.tcp
	e.wg.Add(1)
	e.saveHistoryLocked()
	e.signal()
	e.mu.Unlock()
	go e.runAcceptFile(gen, msgID, absSave, transferCtx, target)
	return nil
}

// incomingFileStateError classifies which incoming file states AcceptFile may
// start from. It returns nil for states the caller may proceed from.
func incomingFileStateError(status string) error {
	switch status {
	case model.FilePendingAccept, model.FileFailed:
		return nil
	case model.FileReceiving:
		return errors.New("文件正在接收中")
	case model.FileDone:
		return errors.New("文件已接收完成")
	case model.FileCancelled:
		return errors.New("文件已取消，无法接收")
	default:
		return fmt.Errorf("当前状态无法接收文件（%s）", status)
	}
}

func (e *Engine) partPath(msgID string) string {
	return filepath.Join(e.partsDir, msgID+".part")
}

// runAcceptFile downloads the bytes missing from the .part file and then
// finalises it into saveDir. Every failure keeps the part on disk and marks
// the message failed with Bytes reflecting what was already stored.
func (e *Engine) runAcceptFile(gen int, msgID, saveDir string, tctx context.Context, target string) {
	defer e.wg.Done()
	partPath := e.partPath(msgID)

	e.mu.Lock()
	sm := e.msgIndex[msgID]
	if gen != e.gen || !e.running || sm == nil || sm.File == nil || sm.File.Status != model.FileReceiving {
		e.mu.Unlock()
		return
	}
	size := sm.File.Size
	packetNo := sm.PacketNo
	fileID := sm.FileID
	e.mu.Unlock()
	if size < 0 || packetNo == "" || fileID == "" {
		e.failIncoming(gen, msgID, "文件信息无效")
		return
	}

	offset := int64(0)
	if fi, err := os.Stat(partPath); err == nil {
		if fi.IsDir() {
			e.failIncoming(gen, msgID, "临时文件路径异常")
			return
		}
		offset = fi.Size()
	} else if !os.IsNotExist(err) {
		e.failIncoming(gen, msgID, "无法读取临时文件："+err.Error())
		return
	}
	if offset > size {
		// A part larger than the offered file cannot be a valid prefix; restart.
		if err := os.Remove(partPath); err != nil && !os.IsNotExist(err) {
			e.failIncoming(gen, msgID, "无法重置临时文件："+err.Error())
			return
		}
		offset = 0
	}

	if offset < size {
		e.updateIncomingProgress(gen, msgID, offset, false)
		if err := e.downloadIntoPart(gen, msgID, target, partPath, packetNo, fileID, offset, size, tctx); err != nil {
			if gen != e.gen {
				return // Stop or target change already recorded the failure
			}
			e.failIncoming(gen, msgID, err.Error())
			return
		}
	} else {
		// Resume offset already equals the expected size (including a
		// zero-byte file): no request is needed, just verify and finalise.
		if offset == 0 {
			f, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY, 0o644)
			if err != nil {
				e.failIncoming(gen, msgID, "无法创建临时文件："+err.Error())
				return
			}
			_ = f.Close()
		}
		e.updateIncomingProgress(gen, msgID, size, false)
	}

	fi, err := os.Stat(partPath)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != size {
		e.failIncoming(gen, msgID, "临时文件校验失败，请重试")
		return
	}
	e.finalizeIncoming(gen, msgID, saveDir, partPath, size)
}

// downloadIntoPart dials the configured target TCP endpoint, sends a
// GETFILEDATA request for the missing byte range and appends the raw bytes to
// partPath. The returned error is the user-facing failure reason.
func (e *Engine) downloadIntoPart(gen int, msgID, target, partPath, packetNo, fileID string, offset, size int64, tctx context.Context) error {
	if err := os.MkdirAll(e.partsDir, 0o755); err != nil {
		return fmt.Errorf("无法创建临时目录：%w", err)
	}
	ctx := context.Background()
	if tctx != nil {
		// Use the transfer context captured when this download started; Stop
		// and target changes cancel it, aborting dials in progress.
		ctx = tctx
	}
	dialTimeout := e.dialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 8 * time.Second
	}
	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(ctx, "tcp4", target)
	if err != nil {
		return fmt.Errorf("连接对端失败：%w", err)
	}
	tc, _ := conn.(*net.TCPConn)
	if !e.trackTransferConn(gen, conn) {
		_ = conn.Close()
		return errors.New("网络状态已变化")
	}
	defer func() {
		_ = conn.Close()
		e.untrackConn(conn)
	}()

	req, err := e.buildFileRequest(gen, packetNo, fileID, offset)
	if err != nil {
		return fmt.Errorf("构造文件请求失败：%w", err)
	}
	if tc != nil {
		_ = tc.SetWriteDeadline(time.Now().Add(10 * time.Second))
	}
	if err := writeAll(conn, req); err != nil {
		return fmt.Errorf("发送文件请求失败：%w", err)
	}
	if tc != nil {
		_ = tc.SetWriteDeadline(time.Time{})
	}

	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("无法写入临时文件：%w", err)
	}
	remaining := size - offset
	got := int64(0)
	buf := make([]byte, 64*1024)
	idle := e.readIdleTimeout
	if idle <= 0 {
		idle = 30 * time.Second
	}
	var readErr error
	for got < remaining {
		want := int64(len(buf))
		if remaining-got < want {
			want = remaining - got
		}
		if tc != nil {
			_ = tc.SetReadDeadline(time.Now().Add(idle))
		}
		n, rerr := conn.Read(buf[:want])
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				readErr = fmt.Errorf("写入临时文件失败：%w", werr)
				break
			}
			got += int64(n)
			e.updateIncomingProgress(gen, msgID, offset+got, true)
		}
		if rerr != nil {
			if got >= remaining {
				break
			}
			if rerr == io.EOF {
				readErr = fmt.Errorf("对方提前关闭连接（已接收 %d/%d 字节）", offset+got, size)
			} else {
				readErr = fmt.Errorf("接收中断：%w", rerr)
			}
			break
		}
	}
	if cerr := f.Close(); readErr == nil && cerr != nil {
		readErr = fmt.Errorf("写入临时文件失败：%w", cerr)
	}
	if readErr == nil && got < remaining {
		readErr = fmt.Errorf("接收不完整（%d/%d 字节）", offset+got, size)
	}
	return readErr
}

func (e *Engine) trackTransferConn(gen int, conn net.Conn) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if gen != e.gen || !e.running {
		return false
	}
	e.conns[conn] = struct{}{}
	return true
}

func (e *Engine) untrackConn(conn net.Conn) {
	e.mu.Lock()
	delete(e.conns, conn)
	e.mu.Unlock()
}

// buildFileRequest builds the GETFILEDATA request packet. FeiQ expects the
// standard lbt6 header and an extra of hex(packetID):hex(fileID):hex(offset)
// WITH a trailing ':' and the whole packet terminated by NUL; without them the
// real FeiQ 3.0.0.x closes the TCP connection right after the request.
func (e *Engine) buildFileRequest(gen int, packetNo, fileID string, offset int64) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if gen != e.gen || !e.running {
		return nil, errors.New("网络已停止")
	}
	extra := formatHexID(packetNo) + ":" + formatHexID(fileID) + ":" + strconv.FormatInt(offset, 16) + ":"
	pkt := buildPacket(BuildVersionField(e.mac), e.nextPacketNoLocked(), e.nickname, e.host, CmdGetFileData, []byte(extra))
	return append(pkt, 0), nil
}

// updateIncomingProgress records received bytes for a download. Memory is
// updated on every chunk; the history file is flushed at most once per
// progressFlush interval (and always at terminal transitions).
func (e *Engine) updateIncomingProgress(gen int, msgID string, bytes int64, allowPersist bool) {
	now := time.Now()
	e.mu.Lock()
	if gen != e.gen {
		e.mu.Unlock()
		return
	}
	sm := e.msgIndex[msgID]
	if sm == nil || sm.File == nil || sm.File.Status != model.FileReceiving {
		e.mu.Unlock()
		return
	}
	sm.File.Bytes = bytes
	e.dirtyProgress = true
	if allowPersist && now.Sub(e.lastProgressFlush) >= e.progressFlush {
		e.saveHistoryLocked()
		e.lastProgressFlush = now
		e.dirtyProgress = false
	}
	e.mu.Unlock()
	e.signal()
}

// failIncoming marks a receiving message failed, keeping Bytes and the part
// file for a later resume. It is ignored when the network generation changed
// (Stop or a target change has already handled the message).
func (e *Engine) failIncoming(gen int, msgID, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if gen != e.gen {
		return
	}
	sm := e.msgIndex[msgID]
	if sm == nil || sm.File == nil || sm.File.Status != model.FileReceiving {
		return
	}
	sm.File.Status = model.FileFailed
	sm.File.Error = reason
	delete(e.active, msgID)
	e.saveHistoryLocked()
	e.signal()
}

// reserveUniquePath claims a fresh destination file name inside dir without
// overwriting anything: "name", then "name (1).ext", "name (2).ext", ... The
// placeholder is created with O_EXCL so even a concurrent external writer
// cannot be clobbered.
func reserveUniquePath(dir, name string) (string, error) {
	name = sanitizeFileName(name)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if base == "" {
		base = name
		ext = ""
	}
	for i := 0; i < 10000; i++ {
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", base, i, ext)
		}
		p := filepath.Join(dir, candidate)
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_ = f.Close()
			return p, nil
		}
		if !os.IsExist(err) {
			return "", err
		}
	}
	return "", errors.New("同名文件过多，无法保存")
}

// restorePart moves a finalised destination back to the part path when the
// message stopped being "receiving" while it was being saved (target change).
func restorePart(dest, partPath string) {
	if err := os.Rename(dest, partPath); err == nil {
		return
	}
	src, err := os.Open(dest)
	if err != nil {
		return
	}
	dst, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		_ = src.Close()
		return
	}
	_, _ = io.Copy(dst, src)
	_ = src.Close()
	_ = dst.Close()
	_ = os.Remove(dest)
}

// finalizeIncoming moves a complete part into saveDir under a unique,
// sanitised name and records SavedPath. It never overwrites an existing file
// and never uses a remote path. If the message was failed while bytes were
// being saved (target changed), the part is restored for a later retry.
func (e *Engine) finalizeIncoming(gen int, msgID, saveDir, partPath string, size int64) {
	e.fsMu.Lock()
	defer e.fsMu.Unlock()

	e.mu.Lock()
	sm := e.msgIndex[msgID]
	if sm == nil || sm.File == nil {
		e.mu.Unlock()
		return
	}
	if sm.File.Status != model.FileReceiving {
		// Failed by a target change while finalising; leave the part alone so
		// a later AcceptFile can resume/finalise it.
		e.mu.Unlock()
		return
	}
	safeName := sanitizeFileName(sm.File.Name)
	e.mu.Unlock()

	dest, err := reserveUniquePath(saveDir, safeName)
	if err != nil {
		e.abortFinalize(gen, msgID, "保存文件失败："+err.Error())
		return
	}
	moveErr := os.Rename(partPath, dest)
	if moveErr != nil {
		// Different volume or a transient rename failure: copy into the
		// destination placeholder we already own, then drop the part.
		src, oerr := os.Open(partPath)
		if oerr != nil {
			_ = os.Remove(dest)
			e.abortFinalize(gen, msgID, "保存文件失败："+oerr.Error())
			return
		}
		dst, cerr := os.OpenFile(dest, os.O_WRONLY|os.O_TRUNC, 0o644)
		if cerr != nil {
			_ = src.Close()
			_ = os.Remove(dest)
			e.abortFinalize(gen, msgID, "保存文件失败："+cerr.Error())
			return
		}
		_, cpErr := io.Copy(dst, src)
		_ = src.Close()
		if closeErr := dst.Close(); cpErr == nil {
			cpErr = closeErr
		}
		if cpErr != nil {
			_ = os.Remove(dest)
			e.abortFinalize(gen, msgID, "保存文件失败："+cpErr.Error())
			return
		}
		if rmErr := os.Remove(partPath); rmErr != nil {
			e.log.Warn("feiq compat: saved file but could not remove part", "part", partPath, "err", rmErr)
		}
	}

	e.mu.Lock()
	sm = e.msgIndex[msgID]
	if sm == nil || sm.File == nil {
		e.mu.Unlock()
		_ = os.Remove(dest)
		return
	}
	if sm.File.Status != model.FileReceiving {
		// The target changed (or the service stopped and this message was
		// failed) while bytes were being saved. Put the part back so nothing
		// is lost and a retry does not have to re-download it.
		e.mu.Unlock()
		restorePart(dest, partPath)
		return
	}
	sm.File.Status = model.FileDone
	sm.File.SavedPath = dest
	sm.File.Bytes = size
	sm.File.Error = ""
	delete(e.active, msgID)
	e.saveHistoryLocked()
	e.signal()
	e.mu.Unlock()
}

// abortFinalize fails a message whose save could not complete, removing only
// the placeholder it created (the part stays intact).
func (e *Engine) abortFinalize(gen int, msgID, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	sm := e.msgIndex[msgID]
	if sm == nil || sm.File == nil || sm.File.Status != model.FileReceiving {
		return
	}
	sm.File.Status = model.FileFailed
	sm.File.Error = reason
	delete(e.active, msgID)
	e.saveHistoryLocked()
	e.signal()
}

// --- conversation management ------------------------------------------------

// DeleteConversation removes every message, pending retry, offer and temporary
// part belonging to peerID, returning how many messages were removed. While
// any transfer for that peer is actively moving bytes it refuses with an error
// and deletes nothing. Other peers' conversations are untouched and the peer
// entry itself stays (like a kept XChat friend).
func (e *Engine) DeleteConversation(peerID string) (int, error) {
	ip, ok := peerIPFromID(peerID)
	if !ok {
		return 0, errors.New("飞秋对端无效")
	}
	peerID = PeerIDPrefix + ip
	e.opMu.Lock()
	defer e.opMu.Unlock()

	e.mu.Lock()
	if e.hasActiveForPeerLocked(peerID) {
		e.mu.Unlock()
		return 0, errors.New("有文件正在传输中，请稍后再删除会话")
	}
	hasWork := false
	for _, sm := range e.msgs {
		if sm.PeerID == peerID {
			hasWork = true
			break
		}
	}
	if !hasWork {
		for _, of := range e.offers {
			if of.peerIP == ip {
				hasWork = true
				break
			}
		}
	}
	if !hasWork {
		for _, p := range e.pending {
			if p.peerIP == ip {
				hasWork = true
				break
			}
		}
	}
	e.mu.Unlock()

	// opMu stops new AcceptFile/SendFiles; an inbound file request could still
	// start serving an already-registered offer, but offers never reference the
	// parts directory. Clear parts first so a cleanup failure leaves the
	// conversation untouched.
	if hasWork {
		if err := e.clearPartsForPeer(peerID); err != nil {
			return 0, fmt.Errorf("清理临时文件失败：%w", err)
		}
	}
	e.mu.Lock()
	if e.hasActiveForPeerLocked(peerID) {
		e.mu.Unlock()
		return 0, errors.New("有文件正在传输中，请稍后再删除会话")
	}
	count := 0
	kept := make([]*storedMessage, 0, len(e.msgs))
	for _, sm := range e.msgs {
		if sm.PeerID == peerID {
			count++
			delete(e.msgIndex, sm.ID)
			continue
		}
		kept = append(kept, sm)
	}
	e.msgs = kept
	for msgID, p := range e.pending {
		if p.peerIP == ip {
			delete(e.pending, msgID)
		}
	}
	for key, of := range e.offers {
		if of.peerIP == ip {
			delete(e.offers, key)
		}
	}
	e.saveHistoryLocked()
	e.signal()
	e.mu.Unlock()
	return count, nil
}

// ForgetOfflinePeer removes an offline peer entry together with its
// conversation, so the merged contact disappears just like deleting an
// offline XChat friend. Online peers are refused; a peer that reconnects later
// reappears through normal discovery.
func (e *Engine) ForgetOfflinePeer(peerID string) (int, error) {
	ip, ok := peerIPFromID(peerID)
	if !ok {
		return 0, errors.New("飞秋对端无效")
	}
	peerID = PeerIDPrefix + ip
	e.mu.Lock()
	if e.running {
		if ps := e.peers[ip]; ps != nil && ps.online {
			e.mu.Unlock()
			return 0, errors.New("对方当前在线，只能删除离线好友")
		}
	}
	e.mu.Unlock()
	n, err := e.DeleteConversation(peerID)
	if err != nil {
		return n, err
	}
	e.mu.Lock()
	if ps := e.peers[ip]; ps != nil && (!e.running || !ps.online) {
		delete(e.peers, ip)
	}
	e.mu.Unlock()
	e.signal()
	return n, nil
}

// hasActiveForPeerLocked reports whether any message of peerID currently has
// bytes moving. Caller holds e.mu.
func (e *Engine) hasActiveForPeerLocked(peerID string) bool {
	for msgID := range e.active {
		if sm := e.msgIndex[msgID]; sm != nil && sm.PeerID == peerID {
			return true
		}
	}
	return false
}

// clearPartsForPeer removes the temporary parts belonging to peerID, plus any
// stale part that no remaining peer message references. Parts owned by other
// peers' messages are kept.
func (e *Engine) clearPartsForPeer(peerID string) error {
	e.mu.Lock()
	keep := make(map[string]bool, len(e.msgs))
	for _, sm := range e.msgs {
		if sm.PeerID != peerID {
			keep[sm.ID] = true
		}
	}
	e.mu.Unlock()
	entries, err := os.ReadDir(e.partsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasSuffix(name, ".part") && keep[strings.TrimSuffix(name, ".part")] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(e.partsDir, name)); err != nil {
			return err
		}
	}
	return nil
}
