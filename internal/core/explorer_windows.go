//go:build windows

package core

import (
	"os/exec"
	"path/filepath"
	"syscall"
)

// revealCmdLine builds the raw Explorer command line for /select. Only the
// path may be quoted: `/select,"C:\dir with space\file"`. Letting os/exec quote
// the whole argument yields `"/select,..."`, which Explorer rejects and
// silently falls back to opening Documents.
func revealCmdLine(path string) string {
	return `explorer.exe /select,"` + path + `"`
}

// revealInExplorer opens Windows Explorer with the file selected.
func revealInExplorer(path string) error {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	cmd := exec.Command("explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: revealCmdLine(path)}
	return cmd.Start()
}

// openDirectoryInExplorer opens Windows Explorer at the given folder.
func openDirectoryInExplorer(path string) error {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return exec.Command("explorer.exe", path).Start()
}
