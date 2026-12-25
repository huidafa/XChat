package main

import (
	"os"
	"os/exec"
	"strings"
)

// This file holds the launch helpers used when a saved default-port change
// restarts XChat.
//
// restartArgs keeps durable launch options (-data, -no-discovery, -debug, a
// custom -discovery-port, etc.) while dropping:
//   - -port: the restarted process must use the newly saved default port rather
//     than an ephemeral command-line override;
//   - -autostart: the user changed a setting interactively, so the new window
//     should be visible, not hidden in the tray.
func restartArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			out = append(out, args[i:]...)
			break
		}
		name, hasValue := flagName(arg)
		switch name {
		case "port":
			if !hasValue && i+1 < len(args) {
				i++ // skip the separate value token
			}
		case "autostart":
			// Boolean flag: -autostart or -autostart=true/false.
		default:
			out = append(out, arg)
		}
	}
	return out
}

func flagName(arg string) (name string, hasValue bool) {
	if !strings.HasPrefix(arg, "-") || arg == "-" || arg == "--" {
		return "", false
	}
	s := strings.TrimLeft(arg, "-")
	if s == "" {
		return "", false
	}
	if i := strings.IndexByte(s, '='); i >= 0 {
		return s[:i], true
	}
	return s, false
}

// restartEnv removes developer automation/snapshot variables from the child's
// environment so the restarted process behaves like a normally launched app
// (and an automation script that triggered the restart cannot run again in a
// loop). Isolation variables such as QINGCHAT_TEST_INSTANCE_SCOPE are kept so
// automated tests remain isolated from a user's real XChat instance.
func restartEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		switch strings.ToUpper(key) {
		case "QINGCHAT_UI_SCRIPT", "QINGCHAT_UI_SCRIPT_FILE", "QINGCHAT_AUTOMATION_LOG",
			"QINGCHAT_SNAPSHOT", "QINGCHAT_SNAPSHOT_DELAY_MS", "QINGCHAT_SNAPSHOT_EXIT":
			continue
		}
		out = append(out, kv)
	}
	return out
}

// relaunchXChat starts a fresh XChat process after the current process has
// released its single-instance mutex and cleaned up its windows/tray. It must
// be called from main only after run() has returned.
func relaunchXChat() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, restartArgs(os.Args[1:])...)
	if wd, wdErr := os.Getwd(); wdErr == nil {
		cmd.Dir = wd
	}
	cmd.Env = restartEnv(os.Environ())
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}
