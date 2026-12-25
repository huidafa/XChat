package ui

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// validateDefaultPort validates the 通用 → 默认端口 input. The app listens for
// QUIC on this UDP port and uses it as the default port for bare seed addresses,
// so it must be a real port and must not collide with the LAN discovery socket.
func validateDefaultPort(text string, discoveryPort int) (int, string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, "请输入默认端口（1–65535）。"
	}
	if len(text) > 5 {
		return 0, "端口需为 1–65535 的数字。"
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return 0, "端口需为 1–65535 的数字。"
		}
	}
	p, err := strconv.Atoi(text)
	if err != nil || p < 1 || p > 65535 {
		return 0, "端口需为 1–65535 的数字。"
	}
	if discoveryPort > 0 && p == discoveryPort {
		return 0, fmt.Sprintf("端口不能与局域网发现端口 %d 相同，请换一个。", discoveryPort)
	}
	return p, ""
}

// portAvailable preflights a candidate UDP port before saving + restarting.
// The current XChat keeps its old listener bound; only a *different* candidate
// is checked. A false negative (a race with another app) is still handled by
// the normal startup error dialog.
func portAvailable(port int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: port})
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
