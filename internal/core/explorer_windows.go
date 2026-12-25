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

// openFileWithDefaultApp opens a file with its associated Windows program.
// Explorer hands a bare file path to the shell, which launches the default
// application (the same gesture as double-clicking it in a folder).
func openFileWithDefaultApp(path string) error {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return exec.Command("explorer.exe", path).Start()
}

// openURLInBrowser hands a web link to the shell's URL protocol handler, which
// opens the default browser. It never goes through cmd.exe, so link text that
// contains shell metacharacters is not interpreted.
func openURLInBrowser(rawURL string) error {
	return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", rawURL).Start()
}
