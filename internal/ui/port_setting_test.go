package ui

import (
	"net"
	"testing"
	"time"
)

func TestValidateDefaultPort(t *testing.T) {
	const discovery = 24255
	valid := []struct {
		text string
		want int
	}{
		{"24256", 24256},
		{" 25160 ", 25160},
		{"1", 1},
		{"65535", 65535},
	}
	for _, tc := range valid {
		got, msg := validateDefaultPort(tc.text, discovery)
		if msg != "" || got != tc.want {
			t.Errorf("validateDefaultPort(%q) = (%d, %q), want (%d, empty)", tc.text, got, msg, tc.want)
		}
	}
	invalid := []string{"", "   ", "0", "65536", "99999", "24255", "abc", "12a", "2 4", "-1", "123456"}
	for _, text := range invalid {
		if _, msg := validateDefaultPort(text, discovery); msg == "" {
			t.Errorf("validateDefaultPort(%q) accepted, want inline error", text)
		}
	}
}

func TestSettingsPortFieldGeometry(t *testing.T) {
	card := settingsPortCardRect()
	field, edit := settingsPortFieldRects()
	if field.X < card.X || field.Y < card.Y || field.X+field.Width > card.X+card.Width || field.Y+field.Height > card.Y+card.Height {
		t.Fatalf("port field %+v lies outside port card %+v", field, card)
	}
	if edit.X < field.X || edit.Y < field.Y || edit.X+edit.Width > field.X+field.Width || edit.Y+edit.Height > field.Y+field.Height {
		t.Fatalf("native port edit %+v lies outside field plate %+v", edit, field)
	}
	if edit.Height < 22 {
		t.Fatalf("native port edit is too short: %+v", edit)
	}
	if field.Width > 100 || field.Height > 36 {
		t.Fatalf("port field should stay compact: %+v", field)
	}
}

func TestPortAvailableReflectsBoundUDPSocket(t *testing.T) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		t.Fatalf("listen temp UDP socket: %v", err)
	}
	port := c.LocalAddr().(*net.UDPAddr).Port
	if portAvailable(port) {
		_ = c.Close()
		t.Fatalf("portAvailable(%d) = true while the port is bound", port)
	}
	_ = c.Close()
	deadline := time.Now().Add(2 * time.Second)
	for !portAvailable(port) {
		if time.Now().After(deadline) {
			t.Fatalf("portAvailable(%d) stayed false after closing the socket", port)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if portAvailable(0) || portAvailable(70000) {
		t.Fatal("out-of-range ports must not be reported as available")
	}
}
