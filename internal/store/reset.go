package store

import (
	"errors"
	"os"
	"path/filepath"
)

// factoryResetFiles are the application-owned state files removed on factory
// reset. User-downloaded files (download dir or other folders) are never touched.
var factoryResetFiles = []string{
	"config.json",   // 配置文件（昵称、端口、主题、地址段等）
	"contacts.json", // 持久好友列表
	"history.jsonl", // 聊天记录历史
	"identity.json", // 本机身份密钥与 NodeID（新电脑首次启动重新生成）
}

// ResetDataFiles deletes persisted config, contacts, chat history and node
// identity (plus broken-config backups) from dir. The caller must close/stop the
// Service first so file handles are released. Missing files are ignored.
// Files in downloads/ and any non-state files are left untouched so user files
// are never deleted. After deletion, opening the store produces a brand-new
// first-run configuration.
func ResetDataFiles(dir string) error {
	var errs []error
	for _, name := range factoryResetFiles {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	// Also remove corrupt-config backup files created by loadConfig.
	for _, pattern := range []string{"config.json.bad-*", "contacts.json.bad-*"} {
		matches, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, m := range matches {
			if err := os.Remove(m); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
