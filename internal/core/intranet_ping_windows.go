package core

import (
	"encoding/binary"
	"math/bits"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows IP Helper ICMP Echo API works for ordinary (non-admin) users, unlike
// raw sockets, so subnet liveness probing needs no elevation and no extra DLL.
//
// Design notes (both earlier designs failed under 1,536 concurrent workers):
//   - synchronous IcmpSendEcho can block for minutes inside the kernel when the
//     ARP/ICMP path stalls, freezing every worker and leaving progress at 99%;
//   - async IcmpSendEcho2 with a tiny wait + close/recreate handle on timeout
//     caused handle explosion and reply-buffer GC races (random crashes).
//
// Current safe design: async IcmpSendEcho2 + Event with a PERSISTENT per-worker
// replyBuf/event/handle, a generous wait (timeoutMS + 1200ms, comfortably above
// the observed ~500ms kernel completion for unreachable targets), and NEVER
// closing/recreating the handle on timeout. A stalled kernel probe therefore
// costs at most ~1.45s and returns false; buffers stay alive for the lifetime
// of the worker so kernel writes can never race with GC, and the reply Address
// is checked against the target to reject stale cross-talk from an older probe.
var (
	iphlpapiDLL         = windows.NewLazySystemDLL("iphlpapi.dll")
	kernel32ICMP        = windows.NewLazySystemDLL("kernel32.dll")
	procIcmpCreateFile  = iphlpapiDLL.NewProc("IcmpCreateFile")
	procIcmpSendEcho2   = iphlpapiDLL.NewProc("IcmpSendEcho2")
	procIcmpCloseHandle = iphlpapiDLL.NewProc("IcmpCloseHandle")
	procCreateEventW    = kernel32ICMP.NewProc("CreateEventW")
	procResetEvent      = kernel32ICMP.NewProc("ResetEvent")
)

const (
	ipStatusSuccess          = 0
	icmpEchoReplyHdrSz       = 8 // Address (uint32) + Status (uint32)
	icmpProbeDataSize        = 32
	icmpReplyBufSize         = 1024
	icmpAsyncWaitSlackMillis = 1200
)

var icmpProbePayload = make([]byte, icmpProbeDataSize)

// icmpPinger owns one ICMP handle, one manual-reset event and one persistent
// reply buffer. Each worker goroutine uses its own instance serially.
type icmpPinger struct {
	handle   uintptr
	event    uintptr
	replyBuf []byte
}

func newICMPPinger() (*icmpPinger, error) {
	h, _, err := procIcmpCreateFile.Call()
	if h == 0 || h == ^uintptr(0) {
		if err == nil {
			err = windows.ERROR_INVALID_HANDLE
		}
		return nil, err
	}
	ev, _, evErr := procCreateEventW.Call(0, 1, 0, 0) // manual-reset, initially non-signaled
	if ev == 0 {
		procIcmpCloseHandle.Call(h)
		if evErr != nil {
			return nil, evErr
		}
		return nil, windows.ERROR_INVALID_HANDLE
	}
	return &icmpPinger{handle: h, event: ev, replyBuf: make([]byte, icmpReplyBufSize)}, nil
}

func (p *icmpPinger) close() {
	if p == nil {
		return
	}
	if p.handle != 0 {
		procIcmpCloseHandle.Call(p.handle)
		p.handle = 0
	}
	if p.event != 0 {
		_ = windows.CloseHandle(windows.Handle(p.event))
		p.event = 0
	}
}

// ping sends one ICMP Echo via IcmpSendEcho2 and waits at most
// timeoutMS + icmpAsyncWaitSlackMillis. It reports true only when a reply for
// this exact target arrives with Status == IP_SUCCESS.
func (p *icmpPinger) ping(ip uint32, timeoutMS uint32) bool {
	if p == nil || p.handle == 0 || len(p.replyBuf) < icmpEchoReplyHdrSz {
		return false
	}
	if timeoutMS == 0 {
		timeoutMS = 250
	}
	procResetEvent.Call(p.event)
	destAddr := bits.ReverseBytes32(ip)
	n, _, _ := procIcmpSendEcho2.Call(
		p.handle, p.event, 0, 0, // handle, event, no APC
		uintptr(destAddr),
		uintptr(unsafe.Pointer(&icmpProbePayload[0])), icmpProbeDataSize,
		0, // default IP options / TTL
		uintptr(unsafe.Pointer(&p.replyBuf[0])), uintptr(len(p.replyBuf)), uintptr(timeoutMS),
	)
	if n != 0 {
		// Completed synchronously; no pending I/O remains on the handle.
		return icmpReplySucceeded(n, p.replyBuf, ip)
	}
	waitRes, _ := windows.WaitForSingleObject(windows.Handle(p.event), uint32(timeoutMS+icmpAsyncWaitSlackMillis))
	if waitRes != 0 { // 0 == WAIT_OBJECT_0 (signaled); timeout/failure -> unreachable
		return false
	}
	return icmpReplySucceeded(1, p.replyBuf, ip)
}

// icmpReplySucceeded checks that a reply arrived with IP_SUCCESS and, when
// wantIP != 0, that the reply Address matches the probed target (rejecting
// stale late replies from an earlier timed-out probe reusing the same buffer).
func icmpReplySucceeded(replyCount uintptr, replyBuf []byte, wantIP uint32) bool {
	if replyCount == 0 || len(replyBuf) < icmpEchoReplyHdrSz {
		return false
	}
	if binary.LittleEndian.Uint32(replyBuf[4:8]) != ipStatusSuccess {
		return false
	}
	if wantIP != 0 && binary.BigEndian.Uint32(replyBuf[0:4]) != wantIP {
		return false
	}
	return true
}
