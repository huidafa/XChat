package main

import (
	"reflect"
	"testing"
)

func TestRestartArgsDropsPortAndAutostart(t *testing.T) {
	cases := []struct {
		in   []string
		want []string
	}{
		{nil, []string{}},
		{
			[]string{"-data", `D:\xchat-test\a`, "-port", "25160", "-no-discovery"},
			[]string{"-data", `D:\xchat-test\a`, "-no-discovery"},
		},
		{
			[]string{"--port=25160", "-discovery-port", "24255", "-debug", "-autostart", "-data", "x"},
			[]string{"-discovery-port", "24255", "-debug", "-data", "x"},
		},
		{
			[]string{"-autostart=false", "--port", "1234", "--no-discovery"},
			[]string{"--no-discovery"},
		},
		{
			[]string{"-data", "x", "--", "-port", "9999"},
			[]string{"-data", "x", "--", "-port", "9999"},
		},
	}
	for _, tc := range cases {
		got := restartArgs(tc.in)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("restartArgs(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRestartEnvStripsAutomationButKeepsIsolation(t *testing.T) {
	in := []string{
		`QINGCHAT_UI_SCRIPT_FILE=C:\tmp\script.txt`,
		`QINGCHAT_UI_SCRIPT=settings`,
		`QINGCHAT_AUTOMATION_LOG=C:\tmp\auto.log`,
		`QINGCHAT_SNAPSHOT=C:\tmp\shot.png`,
		`QINGCHAT_SNAPSHOT_DELAY_MS=0`,
		`QINGCHAT_SNAPSHOT_EXIT=1`,
		`QINGCHAT_TEST_INSTANCE_SCOPE=qa-port-restart`,
		`QINGCHAT_TEST_STARTUP_KEY=Software\XChatTest\e2e`,
		`QINGCHAT_DISABLE_TRAY=1`,
		`PATH=C:\Windows\System32`,
		`SOME_VALUE=a=b=c`,
	}
	got := restartEnv(in)
	want := []string{
		`QINGCHAT_TEST_INSTANCE_SCOPE=qa-port-restart`,
		`QINGCHAT_TEST_STARTUP_KEY=Software\XChatTest\e2e`,
		`QINGCHAT_DISABLE_TRAY=1`,
		`PATH=C:\Windows\System32`,
		`SOME_VALUE=a=b=c`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("restartEnv = %q, want %q", got, want)
	}
}
