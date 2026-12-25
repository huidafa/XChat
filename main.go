// XChat — a serverless LAN messenger for Windows.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lxn/walk"

	"qingchat/internal/core"
	"qingchat/internal/feiq"
	"qingchat/internal/ui"
)

var (
	version   = "0.1.0"
	buildTime = "" // set by build.ps1 (-X main.buildTime=...), RFC3339 local time
)

const (
	appDisplayName   = "XChat"
	defaultDirName   = "XChat"
	legacyDirName    = "QingChat"
	logFileName      = "xchat.log"
	mutexNamePrefix  = "Local\\XChat-"
	logRetention     = 7 * 24 * time.Hour
	logRotationBytes = 2 << 20
	logPruneInterval = time.Hour
)

func main() {
	var (
		dataDir       string
		quicPort      int
		discoveryPort int
		noDiscovery   bool
		debug         bool
		showVersion   bool
		autostart     bool
	)
	flag.StringVar(&dataDir, "data", "", "数据目录（默认 %APPDATA%\\XChat）")
	flag.IntVar(&quicPort, "port", 0, "连接端口（默认使用配置，首次为 24256）")
	flag.IntVar(&discoveryPort, "discovery-port", 0, "局域网发现端口（默认使用配置，首次为 24255）")
	flag.BoolVar(&noDiscovery, "no-discovery", false, "不自动查找同一网络的好友，仅连接已添加的好友地址")
	flag.BoolVar(&debug, "debug", false, "同时把日志输出到标准错误")
	flag.BoolVar(&showVersion, "version", false, "显示版本号后退出")
	flag.BoolVar(&autostart, "autostart", false, "以隐藏到通知区域的方式启动（开机启动项使用）")
	flag.Parse()

	if showVersion {
		if buildTime != "" {
			fmt.Printf("XChat %s (%s/%s, built %s)\n", version, runtime.GOOS, runtime.GOARCH, buildTime)
		} else {
			fmt.Printf("XChat %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		}
		return
	}

	restart, err := run(dataDir, quicPort, discoveryPort, noDiscovery, debug, autostart)
	if err != nil {
		logStartupError(dataDir, err)
		walk.MsgBox(nil, "XChat 启动失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	if restart {
		if err := relaunchXChat(); err != nil {
			walk.MsgBox(nil, "XChat 自动重启失败", "端口设置已保存，但自动重启失败，请手动重新打开 XChat。\r\n\r\n"+err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		}
	}
}

var errAlreadyRunning = errors.New("instance already running")

func defaultDataDirPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return "", errors.New("无法确定用户配置目录，请使用 -data 指定数据目录")
	}
	return filepath.Join(base, defaultDirName), nil
}

func resolveDataDir(dataDir string) (string, error) {
	if dataDir == "" {
		p, err := defaultDataDirPath()
		if err != nil {
			return "", err
		}
		dataDir = p
	}
	return filepath.Abs(dataDir)
}

// migrateLegacyDefaultDir moves data from the pre-rename %APPDATA%\QingChat
// directory to %APPDATA%\XChat. It is called only when the caller did not pass
// an explicit -data directory, and never overwrites an existing new directory.
func migrateLegacyDefaultDir() (migratedFrom string, err error) {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return "", nil
	}
	oldDir := filepath.Join(base, legacyDirName)
	newDir := filepath.Join(base, defaultDirName)
	ok, err := migrateDataDir(oldDir, newDir)
	if !ok {
		return "", err
	}
	return oldDir, nil
}

// migrateDataDir renames oldDir to newDir, falling back to a recursive copy if
// the rename cannot be completed (for example because a file is still open).
// A pre-existing newDir is never touched.
func migrateDataDir(oldDir, newDir string) (bool, error) {
	if _, err := os.Stat(newDir); err == nil {
		return false, nil
	}
	info, err := os.Stat(oldDir)
	if err != nil || !info.IsDir() {
		return false, nil
	}
	if err := os.Rename(oldDir, newDir); err == nil {
		return true, nil
	}
	if err := copyDirTree(oldDir, newDir); err != nil {
		_ = os.RemoveAll(newDir)
		return false, err
	}
	// The copy is complete; removing the old copy is best effort only.
	_ = os.RemoveAll(oldDir)
	return true, nil
}

func copyDirTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			_ = in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		_ = in.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
}

func run(dataDir string, quicPort, discoveryPort int, noDiscovery, debug, startHidden bool) (bool, error) {
	dir, err := resolveDataDir(dataDir)
	if err != nil {
		return false, err
	}
	scopeDir, err := instanceScopeDir(dir)
	if err != nil {
		return false, fmt.Errorf("无法确定单实例范围: %w", err)
	}
	// Check the single-instance scope before touching the data dir or log, so a
	// second launch leaves no extra directory/log behind and exits quietly.
	// Normal launches share one scope per Windows user (regardless of -data);
	// the only exception is the hidden automated-test switch.
	release, mutexErr := acquireInstanceMutex(scopeDir)
	if mutexErr != nil {
		if errors.Is(mutexErr, errAlreadyRunning) {
			if startHidden {
				// The sign-in launch never pops an already-running instance:
				// just leave the existing XChat alone and exit quietly.
				slog.Info("autostart skipped: instance already running")
				return false, nil
			}
			// Default behavior: use the already-running program. The existing
			// instance restores/foregrounds its window; this launcher exits.
			focusExistingInstance(scopeDir)
			return false, nil
		}
		// A non-conflict mutex error shouldn't block startup; warn once the log
		// file is open below.
	} else {
		defer release()
	}

	migratedFrom := ""
	if dataDir == "" {
		migratedFrom, _ = migrateLegacyDefaultDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("无法创建数据目录: %w", err)
	}

	logFile, err := openLogFile(dir)
	if err != nil {
		return false, fmt.Errorf("无法打开日志文件: %w", err)
	}
	defer logFile.Close()
	var logOut io.Writer = logFile
	if debug {
		logOut = io.MultiWriter(logFile, os.Stderr)
	}
	logger := slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)
	logger.Info("XChat starting", "version", version, "build_time", buildTime, "data_dir", dir, "autostart", startHidden)
	if migratedFrom != "" {
		logger.Info("migrated legacy data directory", "from", migratedFrom, "to", dir)
	}
	if mutexErr != nil {
		logger.Warn("single-instance mutex unavailable", "err", mutexErr)
	}
	ctl, ctlErr := createInstanceControl(scopeDir)
	if ctlErr != nil {
		logger.Warn("instance control unavailable", "err", ctlErr)
	} else {
		defer ctl.Close()
	}

	svc, err := core.NewService(core.Options{
		DataDir:          dir,
		QUICPort:         quicPort,
		DiscoveryPort:    discoveryPort,
		DisableDiscovery: noDiscovery,
		// Heal contact books polluted by old PEX versions (offline/test ghosts
		// such as 127.0.0.1:25091 and <own-IP>:25150) on startup. Multi-instance
		// test runs legitimately use loopback contacts and opt out.
		PurgeLegacyGhostContacts: !multiInstanceForTesting(),
		Logger:                   logger,
	})
	if err != nil {
		return false, fmt.Errorf("初始化核心服务失败: %w", err)
	}
	if err := svc.Start(); err != nil {
		svc.Stop()
		// Keep transport details in xchat.log; the dialog shows plain language.
		logger.Error("network service start failed", "err", err)
		return false, errors.New("启动网络服务失败。\r\n\r\n请检查连接端口是否被占用，或防火墙是否拦截了 XChat。")
	}
	logger.Info("network service started", "node_id", svc.Self().NodeID, "quic_port", svc.Self().QUICPort, "discovery_port", svc.Self().DiscoveryPort, "discovery", svc.Self().DiscoveryActive)
	// Optional Feiq/IPMsg compatibility runs beside XChat's own QUIC service.
	// It is disabled by default, uses its own config/history/sockets, and any
	// failure here is isolated from XChat's normal LAN communication. Its peer
	// list is shared with XChat's 「好友与网段」 (config seeds) plus the local
	// directly-attached private subnets (the broadcast domain auto-discovery
	// skips; FeiQ is unicast-only so it needs to probe that segment itself) via
	// a single read-only provider callback; removing that callback +
	// internal/feiq is enough to drop the feature.
	var feiqCompat *feiq.Engine
	if fq, fqErr := feiq.New(feiq.Options{
		DataDir:  dir,
		Logger:   logger,
		Nickname: svc.Self().Name,
		Targets: func() []string {
			ips := core.ExpandSeedIPs(svc.Store().Config().Seeds)
			return append(ips, feiq.LocalSubnetIPs()...)
		},
		// Mirror XChat's 「自动接收文件」 setting and download directory so
		// incoming FeiQ files follow the same behaviour as XChat files.
		AutoAcceptFiles: func() (bool, string) {
			cfg := svc.Store().Config()
			dir := strings.TrimSpace(cfg.DownloadDir)
			if dir == "" {
				dir = svc.Self().DownloadDir
			}
			return cfg.AutoAcceptFiles, dir
		},
	}); fqErr != nil {
		logger.Warn("feiq compat init failed; XChat continues", "err", fqErr)
	} else {
		feiqCompat = fq
		defer feiqCompat.Stop()
		if startErr := feiqCompat.Start(); startErr != nil {
			logger.Warn("feiq compat start failed; XChat continues", "err", startErr)
		} else if st := feiqCompat.Status(); st.Running {
			logger.Info("feiq compat started", "port", st.Port, "peers", st.PeerCount)
		}
	}
	if shouldApplyDefaultStartup() {
		if applied, err := ui.EnsureDefaultLaunchAtStartup(svc.Store()); err != nil {
			logger.Warn("default launch-at-startup setup failed", "err", err)
		} else if applied {
			logger.Info("launch-at-startup enabled by default")
		}
	}

	uiOpts := ui.Options{
		Version:     version,
		BuildTime:   buildTime,
		DataDir:     dir,
		StartHidden: startHidden,
	}
	if feiqCompat != nil {
		uiOpts.Feiq = feiqCompat
	}
	app, err := ui.NewAppWithOptions(svc, uiOpts)
	if err != nil {
		svc.Stop()
		return false, fmt.Errorf("创建界面失败: %w", err)
	}
	// Developer smoke-test hook: capture a screenshot of the running window
	// and optionally exit. Never active unless QINGCHAT_SNAPSHOT is set.
	if snapPath := os.Getenv("QINGCHAT_SNAPSHOT"); snapPath != "" {
		delayMS := 1500
		if v, err := strconv.Atoi(os.Getenv("QINGCHAT_SNAPSHOT_DELAY_MS")); err == nil && v >= 0 {
			delayMS = v
		}
		autoExit := os.Getenv("QINGCHAT_SNAPSHOT_EXIT") == "1"
		go func() {
			time.Sleep(time.Duration(delayMS) * time.Millisecond)
			app.TakeScreenshot(snapPath)
			if autoExit {
				time.Sleep(500 * time.Millisecond)
				app.Quit()
			}
		}()
	}
	logger.Info("UI created, entering message loop")
	app.StartAutomation()
	var stopControl func()
	if ctl != nil {
		stop := make(chan struct{})
		go ctl.watch(app, stop, logger)
		stopControl = func() { close(stop) }
	}
	runErr := app.Run()
	if stopControl != nil {
		stopControl()
	}
	if runErr != nil {
		return false, runErr
	}
	if app.RestartRequested() {
		logger.Info("XChat restarting after settings change")
		return true, nil
	}
	logger.Info("XChat exited")
	return false, nil
}

// shouldApplyDefaultStartup gates the first-run automatic Run-key registration
// so unit tests and UI screenshot automation never touch the real Run key.
// Pointing QINGCHAT_TEST_STARTUP_KEY at an isolated Software\XChatTest\ key opts in.
func shouldApplyDefaultStartup() bool {
	if p := strings.TrimSpace(os.Getenv("QINGCHAT_TEST_STARTUP_KEY")); strings.HasPrefix(p, `Software\XChatTest\`) {
		return true
	}
	if flag.Lookup("test.v") != nil || strings.HasSuffix(strings.ToLower(os.Args[0]), ".test.exe") {
		return false
	}
	for _, key := range []string{"QINGCHAT_UI_SCRIPT", "QINGCHAT_UI_SCRIPT_FILE", "QINGCHAT_SNAPSHOT"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return false
		}
	}
	return true
}

// retentionLogFile is the process log handle: it keeps only the newest seven
// days of log lines. Expired entries are pruned from xchat.log (and its .old
// rotation) when the process starts and periodically during long sessions; the
// existing 2 MB startup rotation still caps the current file size.
type retentionLogFile struct {
	mu        sync.Mutex
	path      string
	f         *os.File
	nextPrune time.Time
}

func openLogFile(dir string) (*retentionLogFile, error) {
	path := filepath.Join(dir, logFileName)
	now := time.Now()
	pruneLogSet(path, now.Add(-logRetention))
	if st, err := os.Stat(path); err == nil && st.Size() > logRotationBytes {
		oldPath := path + ".old"
		_ = os.Remove(oldPath)
		_ = os.Rename(path, oldPath)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &retentionLogFile{path: path, f: f, nextPrune: now.Add(logPruneInterval)}, nil
}

func (l *retentionLogFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !time.Now().Before(l.nextPrune) {
		l.pruneLocked(time.Now())
	}
	if l.f == nil {
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return 0, err
		}
		l.f = f
	}
	return l.f.Write(p)
}

func (l *retentionLogFile) pruneLocked(now time.Time) {
	l.nextPrune = now.Add(logPruneInterval)
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
	pruneLogSet(l.path, now.Add(-logRetention))
	if st, err := os.Stat(l.path); err == nil && st.Size() > logRotationBytes {
		oldPath := l.path + ".old"
		_ = os.Remove(oldPath)
		_ = os.Rename(l.path, oldPath)
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		l.f = f
	} else {
		// Retry on the next write instead of dropping the handle forever.
		l.nextPrune = now
	}
}

func (l *retentionLogFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// pruneLogSet trims expired lines from the active log and its .old rotation;
// an empty .old file is removed entirely.
func pruneLogSet(path string, cutoff time.Time) {
	_, _ = pruneLogFileByAge(path, cutoff)
	oldPath := path + ".old"
	if _, err := pruneLogFileByAge(oldPath, cutoff); err == nil {
		if st, statErr := os.Stat(oldPath); statErr == nil && st.Size() == 0 {
			_ = os.Remove(oldPath)
		}
	}
}

// logLineTime extracts the timestamp slog (or logStartupError) puts at the
// start of a log line. Non-timestamped lines are kept by the pruner.
func logLineTime(line []byte) (time.Time, bool) {
	s := strings.TrimSpace(string(line))
	if s == "" {
		return time.Time{}, false
	}
	var raw string
	if strings.HasPrefix(s, "time=") {
		rest := s[len("time="):]
		if i := strings.IndexByte(rest, ' '); i >= 0 {
			raw = rest[:i]
		} else {
			raw = rest
		}
		raw = strings.Trim(raw, `"`)
	} else if s[0] >= '0' && s[0] <= '9' {
		if i := strings.IndexByte(s, ' '); i >= 0 {
			raw = s[:i]
		} else {
			raw = s
		}
	} else {
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts, true
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts, true
	}
	return time.Time{}, false
}

// pruneLogFileByAge removes lines older than cutoff from path via an atomic
// rewrite. Non-timestamped lines and lines at/after cutoff are preserved.
func pruneLogFileByAge(path string, cutoff time.Time) (int, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	kept := make([]byte, 0, len(data))
	keptLines, dropped := 0, 0
	for _, ln := range lines {
		if len(ln) == 0 {
			continue
		}
		if ts, ok := logLineTime(ln); ok && ts.Before(cutoff) {
			dropped++
			continue
		}
		kept = append(kept, ln...)
		if len(bytes.TrimSpace(ln)) > 0 {
			keptLines++
		}
	}
	if dropped == 0 {
		return keptLines, nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".xchat-log-*.tmp")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(kept); err != nil {
		return 0, err
	}
	if err := tmp.Sync(); err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, path); err != nil {
		return 0, err
	}
	ok = true
	return keptLines, nil
}

func logStartupError(dataDir string, err error) {
	dir, derr := resolveDataDir(dataDir)
	if derr != nil {
		return
	}
	_ = os.MkdirAll(dir, 0o700)
	f, ferr := os.OpenFile(filepath.Join(dir, logFileName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if ferr != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "%s level=ERROR msg=%q\n", time.Now().Format(time.RFC3339), err.Error())
}
