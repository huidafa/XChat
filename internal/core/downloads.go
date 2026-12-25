package core

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// DownloadDirStats describes the contents of the configured download
// directory, including received files, subdirectories and the .qingchat part
// shards kept for resumable transfers.
type DownloadDirStats struct {
	Dir   string
	Files int
	Dirs  int
	Bytes int64
}

// DownloadDirUsage scans the configured download directory recursively without
// following symbolic links. A missing or unreadable directory reports zero.
func (s *Service) DownloadDirUsage() DownloadDirStats {
	cfg := s.store.Config()
	usage := DownloadDirStats{Dir: cfg.DownloadDir}
	if cfg.DownloadDir == "" {
		return usage
	}
	usage.Files, usage.Dirs, usage.Bytes = dirUsage(cfg.DownloadDir)
	return usage
}

func dirUsage(root string) (files, dirs int, bytes int64) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != root {
				dirs++
			}
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			return nil
		}
		files++
		bytes += info.Size()
		return nil
	})
	return
}

// ClearDownloadDir removes every file and subdirectory inside the configured
// download directory (received files, leftover .part shards and the .qingchat
// temp folder) while keeping the download directory itself. Chat history,
// contacts, settings and files outside the download directory are untouched.
// An actively streaming transfer blocks clearing with ErrTransferInProgress;
// idle incoming transfer bookkeeping is dropped so the next retry restarts
// cleanly from byte zero instead of resuming from a deleted .part file.
func (s *Service) ClearDownloadDir() error {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()

	s.mu.Lock()
	for _, st := range s.outStates {
		if st.phase == "sending" {
			s.mu.Unlock()
			return ErrTransferInProgress
		}
	}
	for _, st := range s.inStates {
		if st.active {
			s.mu.Unlock()
			return ErrTransferInProgress
		}
	}
	s.inStates = make(map[string]*inTransfer)
	s.mu.Unlock()

	cfg := s.store.Config()
	dir := cfg.DownloadDir
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var errs []error
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
