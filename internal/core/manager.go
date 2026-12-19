// Package core manages the external sing-box binary discovery, configuration
// validation (`sing-box check`), process lifecycle, log ring buffer, and
// safe reload with automatic rollback.
package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"boxarchive/internal/config"
)

// Status represents the sing-box core runtime state.
type Status string

const (
	StatusStopped   Status = "stopped"
	StatusStarting  Status = "starting"
	StatusRunning   Status = "running"
	StatusReloading Status = "reloading"
	StatusError     Status = "error"

	defaultHealthWindow = 1200 * time.Millisecond
	stopGraceTimeout    = 3 * time.Second
	maxLogEntries       = 200
	maxLogLineBytes     = 512
	maxRawLogLineBytes  = 2048
)

// LogEntry holds a single log line from sing-box or the manager.
type LogEntry struct {
	Seq     uint64
	Time    time.Time
	Source  string
	Level   string
	Message string
	Spans   []LogSpan
}

// Snapshot is an immutable view of Manager state for UI and tray consumers.
type Snapshot struct {
	Status     Status
	PID        int
	ConfigPath string
	BinaryPath string
	LastError  string
	StartedAt  time.Time
}

// RollbackError indicates a reload failed and describes the rollback outcome.
type RollbackError struct {
	Cause       error
	RollbackErr error
}

func (e *RollbackError) Error() string {
	if e.RollbackErr != nil {
		return fmt.Sprintf("重载新配置失败 (%v)，且回滚上一版本失败 (%v)", e.Cause, e.RollbackErr)
	}
	return fmt.Sprintf("重载新配置失败，已自动回滚至上一可用配置: %v", e.Cause)
}

func (e *RollbackError) Unwrap() error { return e.Cause }

// Option configures a Manager instance.
type Option func(*Manager)

// WithHealthWindow overrides how long Start waits to confirm the process stays alive.
func WithHealthWindow(d time.Duration) Option {
	return func(m *Manager) {
		if d > 0 {
			m.healthWindow = d
		}
	}
}

type activeRun struct {
	cmd      *exec.Cmd
	done     chan struct{}
	stopping bool
	waitErr  error
}

// Manager supervises the external sing-box child process.
type Manager struct {
	opMu         sync.Mutex
	mu           sync.Mutex
	healthWindow time.Duration

	status     Status
	active     *activeRun
	configPath string
	binaryPath string
	lastError  string
	startedAt  time.Time

	logs          []LogEntry
	logSeq        uint64
	onStateChange func(Snapshot)
	onLog         func(LogEntry)
	onUnexpected  func(error)
}

// NewManager creates a core Manager.
func NewManager(opts ...Option) *Manager {
	m := &Manager{
		healthWindow: defaultHealthWindow,
		status:       StatusStopped,
		logs:         make([]LogEntry, 0, 32),
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// SetCallbacks sets lifecycle callbacks invoked off-lock.
func (m *Manager) SetCallbacks(onState func(Snapshot), onLog func(LogEntry), onUnexpected func(error)) {
	m.mu.Lock()
	m.onStateChange = onState
	m.onLog = onLog
	m.onUnexpected = onUnexpected
	m.mu.Unlock()
}

// ResolveBinary locates the sing-box executable from customPath, exeDir, or PATH.
func ResolveBinary(customPath, exeDir string) (string, error) {
	binName := "sing-box"
	if runtime.GOOS == "windows" {
		binName = "sing-box.exe"
	}

	custom := strings.TrimSpace(customPath)
	if custom != "" {
		if !strings.ContainsAny(custom, `/\`) {
			p, err := exec.LookPath(custom)
			if err != nil {
				return "", fmt.Errorf("未在 PATH 中找到指定的 sing-box (%s): %w", custom, err)
			}
			return p, nil
		}
		info, err := os.Stat(custom)
		if err != nil {
			return "", fmt.Errorf("指定的 sing-box 路径不可用 (%s): %w", custom, err)
		}
		if info.IsDir() {
			return "", fmt.Errorf("指定的 sing-box 路径是目录而非可执行文件: %s", custom)
		}
		return custom, nil
	}

	if exeDir != "" {
		localBin := filepath.Join(exeDir, binName)
		if info, err := os.Stat(localBin); err == nil && !info.IsDir() {
			return localBin, nil
		}
	}

	p, err := exec.LookPath(binName)
	if err != nil {
		return "", fmt.Errorf("未在程序目录或系统 PATH 中找到 %s，请在设置中指定路径", binName)
	}
	return p, nil
}

// ResolveActiveBinary resolves the sing-box binary with priority:
// ActiveCoreID (managed/imported) -> Settings.SingBoxPath -> ExeDir -> PATH.
func ResolveActiveBinary(state config.AppState, paths *config.Paths) (string, error) {
	if strings.TrimSpace(state.ActiveCoreID) != "" {
		for _, mc := range state.ManagedCores {
			if mc.ID == state.ActiveCoreID {
				p := config.ResolveManagedCorePath(paths, mc)
				if p == "" {
					return "", fmt.Errorf("已激活的内核「%s」路径为空", mc.Name)
				}
				info, err := os.Stat(p)
				if err != nil {
					return "", fmt.Errorf("已激活的内核「%s」不可用 (%s): %w", mc.Name, p, err)
				}
				if info.IsDir() {
					return "", fmt.Errorf("已激活的内核「%s」路径是目录而非可执行文件: %s", mc.Name, p)
				}
				return p, nil
			}
		}
		return "", fmt.Errorf("未找到已激活的托管内核 (%s)", state.ActiveCoreID)
	}
	return ResolveBinary(state.Settings.SingBoxPath, paths.ExeDir())
}

// CheckVersion runs `<binPath> version` and returns a concise version line.
func CheckVersion(ctx context.Context, binPath string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cctx, binPath, "version")
	configureCmd(cmd)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" {
			return "", fmt.Errorf("%s", text)
		}
		return "", err
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line, nil
		}
	}
	return "sing-box (unknown version)", nil
}

// ValidateConfig checks JSON structure and executes `sing-box check -c <configPath>`.
func ValidateConfig(ctx context.Context, binPath, configPath string) error {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("配置不是有效的 JSON 对象（可能订阅返回了错误页面）: %w", err)
	}

	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cctx, binPath, "check", "-c", configPath)
	configureCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(out))
		if detail != "" {
			return fmt.Errorf("sing-box check 校验失败:\n%s", detail)
		}
		return fmt.Errorf("sing-box check 校验失败: %w", err)
	}
	return nil
}

// Snapshot returns the current Manager state safely.
func (m *Manager) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *Manager) snapshotLocked() Snapshot {
	pid := 0
	if m.active != nil && m.active.cmd != nil && m.active.cmd.Process != nil {
		pid = m.active.cmd.Process.Pid
	}
	return Snapshot{
		Status:     m.status,
		PID:        pid,
		ConfigPath: m.configPath,
		BinaryPath: m.binaryPath,
		LastError:  m.lastError,
		StartedAt:  m.startedAt,
	}
}

// IsRunning reports whether sing-box is currently running or reloading.
func (m *Manager) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status == StatusRunning || m.status == StatusStarting || m.status == StatusReloading
}

// Logs returns a copy of buffered log entries.
func (m *Manager) Logs() []LogEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.logs) == 0 {
		return nil
	}
	cp := make([]LogEntry, len(m.logs))
	copy(cp, m.logs)
	return cp
}

// LogMeta returns the latest monotonic log sequence and buffered entry count
// without allocating or copying log entries.
func (m *Manager) LogMeta() (seq uint64, count int) {
	m.mu.Lock()
	seq, count = m.logSeq, len(m.logs)
	m.mu.Unlock()
	return seq, count
}

// ClearLogs clears all buffered log entries and releases string references.
func (m *Manager) ClearLogs() {
	m.mu.Lock()
	clear(m.logs)
	m.logs = nil
	m.logSeq++
	m.mu.Unlock()
}

// AppendAppLog adds an application-level log entry.
func (m *Manager) AppendAppLog(level, message string) {
	m.appendLog(LogEntry{
		Time:    time.Now(),
		Source:  "app",
		Level:   level,
		Message: message,
	})
}

// AppendRawCoreLog parses an ANSI-colored sing-box log line and appends it to
// the ring buffer with source "sing-box" and styled spans.
func (m *Manager) AppendRawCoreLog(rawLine string) {
	plain, spans := ParseANSILine(rawLine, true, maxLogLineBytes)
	if plain == "" {
		return
	}
	m.appendLog(LogEntry{
		Time:    time.Now(),
		Source:  "sing-box",
		Level:   inferLogLevel(plain, "info"),
		Message: plain,
		Spans:   spans,
	})
}

func (m *Manager) appendLog(entry LogEntry) {
	if len(entry.Spans) == 0 {
		entry.Message = truncateLogLine(entry.Message, maxLogLineBytes)
	}
	m.mu.Lock()
	m.logSeq++
	entry.Seq = m.logSeq
	if len(m.logs) >= maxLogEntries {
		copy(m.logs, m.logs[1:])
		m.logs[len(m.logs)-1] = entry
	} else {
		m.logs = append(m.logs, entry)
	}
	cb := m.onLog
	m.mu.Unlock()
	if cb != nil {
		cb(entry)
	}
}

func truncateLogLine(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes - 3
	if cut < 0 {
		cut = 0
	}
	// Avoid splitting a multi-byte UTF-8 rune.
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + "..."
}

func (m *Manager) emitState() {
	m.mu.Lock()
	snap := m.snapshotLocked()
	cb := m.onStateChange
	m.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
}

// Start launches sing-box with configPath and workDir, waiting briefly to verify
// it does not fail immediately on startup.
func (m *Manager) Start(binPath, configPath, workDir string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.startLocked(binPath, configPath, workDir, false)
}

func (m *Manager) startLocked(binPath, configPath, workDir string, isReload bool) error {
	if _, err := os.Stat(configPath); err != nil {
		err := fmt.Errorf("配置文件不存在 (%s): %w", configPath, err)
		m.setErrorState(err.Error())
		return err
	}
	if workDir != "" {
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			err := fmt.Errorf("创建工作目录失败: %w", err)
			m.setErrorState(err.Error())
			return err
		}
	}

	m.stopCurrentLocked()

	m.mu.Lock()
	if isReload {
		m.status = StatusReloading
	} else {
		m.status = StatusStarting
	}
	m.binaryPath = binPath
	m.configPath = configPath
	m.lastError = ""
	m.mu.Unlock()
	m.emitState()

	args := []string{"run", "-c", configPath}
	if workDir != "" {
		args = append(args, "-D", workDir)
	}
	cmd := exec.Command(binPath, args...)
	configureCmd(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		m.setErrorState(err.Error())
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		m.setErrorState(err.Error())
		return err
	}

	if err := cmd.Start(); err != nil {
		err := fmt.Errorf("启动 sing-box 失败: %w", err)
		m.setErrorState(err.Error())
		return err
	}

	run := &activeRun{
		cmd:  cmd,
		done: make(chan struct{}),
	}
	m.mu.Lock()
	m.active = run
	m.startedAt = time.Now()
	m.mu.Unlock()

	m.appendLog(LogEntry{
		Time:    time.Now(),
		Source:  "app",
		Level:   "info",
		Message: fmt.Sprintf("启动 sing-box (PID %d): %s", cmd.Process.Pid, filepath.Base(configPath)),
	})

	var errLinesMu sync.Mutex
	var recentErrs []string
	recordRecent := func(line string) {
		errLinesMu.Lock()
		if len(recentErrs) >= 8 {
			recentErrs = append(recentErrs[1:], line)
		} else {
			recentErrs = append(recentErrs, line)
		}
		errLinesMu.Unlock()
	}

	var pipesWG sync.WaitGroup
	pipesWG.Add(2)
	go m.readPipe(&pipesWG, stdout, "info", nil)
	go m.readPipe(&pipesWG, stderr, "warn", recordRecent)

	go func() {
		pipesWG.Wait()
		run.waitErr = cmd.Wait()
		close(run.done)
	}()

	timer := time.NewTimer(m.healthWindow)
	defer timer.Stop()

	select {
	case <-run.done:
		errLinesMu.Lock()
		detail := strings.Join(recentErrs, "\n")
		errLinesMu.Unlock()
		var msg string
		if detail != "" {
			msg = fmt.Sprintf("sing-box 启动后立即退出 (%v):\n%s", run.waitErr, detail)
		} else if run.waitErr != nil {
			msg = fmt.Sprintf("sing-box 启动后立即退出: %v", run.waitErr)
		} else {
			msg = "sing-box 启动后意外退出 (exit 0)"
		}
		m.mu.Lock()
		if m.active == run {
			m.active = nil
		}
		m.status = StatusError
		m.lastError = msg
		m.mu.Unlock()
		m.emitState()
		return errors.New(msg)

	case <-timer.C:
		m.mu.Lock()
		m.status = StatusRunning
		m.lastError = ""
		m.mu.Unlock()
		m.emitState()

		go m.watchRun(run)
		return nil
	}
}

func (m *Manager) watchRun(run *activeRun) {
	<-run.done

	m.mu.Lock()
	stopping := run.stopping
	isCurrent := m.active == run
	if isCurrent {
		m.active = nil
	}
	var cb func(error)
	if isCurrent && !stopping {
		if run.waitErr != nil {
			m.status = StatusError
			m.lastError = fmt.Sprintf("sing-box 意外退出: %v", run.waitErr)
		} else {
			m.status = StatusStopped
			m.lastError = "sing-box 已意外停止"
		}
		cb = m.onUnexpected
	}
	m.mu.Unlock()

	if isCurrent && !stopping {
		m.appendLog(LogEntry{
			Time:    time.Now(),
			Source:  "app",
			Level:   "error",
			Message: fmt.Sprintf("sing-box 进程异常退出: %v", run.waitErr),
		})
		m.emitState()
		if cb != nil {
			cb(run.waitErr)
		}
	}
}

func (m *Manager) readPipe(wg *sync.WaitGroup, r io.ReadCloser, defaultLevel string, onLine func(string)) {
	defer wg.Done()
	reader := bufio.NewReaderSize(r, 4*1024)
	var lineBuf []byte
	for {
		frag, isPrefix, err := reader.ReadLine()
		if len(frag) > 0 && len(lineBuf) < maxRawLogLineBytes {
			need := maxRawLogLineBytes - len(lineBuf)
			if len(frag) > need {
				lineBuf = append(lineBuf, frag[:need]...)
			} else {
				lineBuf = append(lineBuf, frag...)
			}
		}
		if isPrefix {
			if err == nil {
				continue
			}
		}
		if len(lineBuf) > 0 {
			rawLine := strings.TrimRight(string(lineBuf), "\r\n")
			lineBuf = lineBuf[:0]
			if rawLine != "" {
				plain, spans := ParseANSILine(rawLine, true, maxLogLineBytes)
				if plain != "" {
					lvl := inferLogLevel(plain, defaultLevel)
					if onLine != nil {
						onLine(plain)
					}
					m.appendLog(LogEntry{
						Time:    time.Now(),
						Source:  "sing-box",
						Level:   lvl,
						Message: plain,
						Spans:   spans,
					})
				}
			}
		}
		if err != nil {
			break
		}
	}
}

func inferLogLevel(line, fallback string) string {
	trimmed := strings.TrimLeft(line, " \t")
	if strings.HasPrefix(trimmed, "[") {
		trimmed = trimmed[1:]
	}
	end := 0
	for end < len(trimmed) {
		ch := trimmed[end]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
			end++
			continue
		}
		break
	}
	if end > 0 {
		switch strings.ToLower(trimmed[:end]) {
		case "fatal", "panic", "error":
			return "error"
		case "warn", "warning":
			return "warn"
		case "info", "debug", "trace":
			return "info"
		}
	}

	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "fatal") || strings.Contains(lower, "error") || strings.Contains(lower, "panic"):
		return "error"
	case strings.Contains(lower, "warn"):
		return "warn"
	case strings.Contains(lower, "info") || strings.Contains(lower, "debug"):
		return "info"
	default:
		return fallback
	}
}

func (m *Manager) setErrorState(msg string) {
	m.mu.Lock()
	m.status = StatusError
	m.lastError = msg
	m.mu.Unlock()
	m.appendLog(LogEntry{
		Time:    time.Now(),
		Source:  "app",
		Level:   "error",
		Message: msg,
	})
	m.emitState()
}

// Stop terminates the running sing-box child process and waits for exit.
func (m *Manager) Stop() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.stopCurrentLocked()
	m.mu.Lock()
	m.status = StatusStopped
	m.lastError = ""
	m.mu.Unlock()
	m.emitState()
	return nil
}

func (m *Manager) stopCurrentLocked() {
	m.mu.Lock()
	run := m.active
	if run != nil {
		run.stopping = true
	}
	m.mu.Unlock()

	if run == nil {
		return
	}

	m.appendLog(LogEntry{
		Time:    time.Now(),
		Source:  "app",
		Level:   "info",
		Message: "正在停止 sing-box...",
	})

	terminateGraceful(run.cmd)

	timer := time.NewTimer(stopGraceTimeout)
	select {
	case <-run.done:
		timer.Stop()
	case <-timer.C:
		terminateForce(run.cmd)
		<-run.done
	}

	m.mu.Lock()
	if m.active == run {
		m.active = nil
	}
	m.mu.Unlock()
}

// Reload stops the current instance and starts sing-box with newConfigPath.
// If starting newConfigPath fails and backupConfigPath exists, it rolls back
// backupConfigPath -> newConfigPath and restarts the previous working config.
func (m *Manager) Reload(binPath, newConfigPath, backupConfigPath, workDir string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	m.status = StatusReloading
	m.mu.Unlock()
	m.emitState()

	err := m.startLocked(binPath, newConfigPath, workDir, true)
	if err == nil {
		return nil
	}

	if backupConfigPath == "" {
		return err
	}
	bakData, readErr := os.ReadFile(backupConfigPath)
	if readErr != nil || len(bytes.TrimSpace(bakData)) == 0 {
		return err
	}

	m.appendLog(LogEntry{
		Time:    time.Now(),
		Source:  "app",
		Level:   "warn",
		Message: fmt.Sprintf("新配置启动失败，正在回滚至上一可用配置: %v", err),
	})

	if writeErr := config.AtomicWriteFile(newConfigPath, bakData, 0o600); writeErr != nil {
		return &RollbackError{Cause: err, RollbackErr: writeErr}
	}
	if rbStartErr := m.startLocked(binPath, newConfigPath, workDir, true); rbStartErr != nil {
		return &RollbackError{Cause: err, RollbackErr: rbStartErr}
	}
	return &RollbackError{Cause: err}
}

// ReloadBinary restarts sing-box using newBinPath; if starting fails and
// prevBinPath is available and distinct, it rolls back to prevBinPath.
func (m *Manager) ReloadBinary(newBinPath, prevBinPath, configPath, workDir string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	m.status = StatusReloading
	m.mu.Unlock()
	m.emitState()

	err := m.startLocked(newBinPath, configPath, workDir, true)
	if err == nil {
		return nil
	}
	if prevBinPath == "" || filepath.Clean(prevBinPath) == filepath.Clean(newBinPath) {
		return err
	}

	m.appendLog(LogEntry{
		Time:    time.Now(),
		Source:  "app",
		Level:   "warn",
		Message: fmt.Sprintf("切换内核启动失败，正在回滚至上一内核: %v", err),
	})
	if rbErr := m.startLocked(prevBinPath, configPath, workDir, true); rbErr != nil {
		return &RollbackError{Cause: err, RollbackErr: rbErr}
	}
	return &RollbackError{Cause: err}
}
