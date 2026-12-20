package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	// DefaultPreprocessTimeout bounds execution time of user-supplied preprocess commands.
	DefaultPreprocessTimeout = 30 * time.Second
	maxPreprocessOutputBytes = 20 << 20 // 20 MiB
	maxPreprocessStderrBytes = 2048
)

// PreprocessContext provides working directory and subscription metadata to preprocess commands.
type PreprocessContext struct {
	WorkDir     string
	SubID       string
	SubName     string
	ProfilePath string
}

// PreprocessResult captures output, stderr diagnostics, and elapsed time.
type PreprocessResult struct {
	Output   []byte
	Stderr   string
	Duration time.Duration
}

// RunPreprocess executes cmdLine via the platform shell, piping input via stdin
// and reading the resulting config bytes from stdout.
func RunPreprocess(ctx context.Context, cmdLine string, input []byte, pctx PreprocessContext) (PreprocessResult, error) {
	return runPreprocessWithTimeout(ctx, cmdLine, input, pctx, DefaultPreprocessTimeout)
}

func runPreprocessWithTimeout(ctx context.Context, cmdLine string, input []byte, pctx PreprocessContext, timeout time.Duration) (PreprocessResult, error) {
	trimmed := strings.TrimSpace(cmdLine)
	if trimmed == "" {
		return PreprocessResult{Output: input}, nil
	}
	if timeout <= 0 {
		timeout = DefaultPreprocessTimeout
	}

	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(cctx, "cmd", "/C", trimmed)
	} else {
		cmd = exec.CommandContext(cctx, "sh", "-c", trimmed)
	}
	configureCmd(cmd)
	cmd.Cancel = func() error {
		terminateForce(cmd)
		return nil
	}
	cmd.WaitDelay = 2 * time.Second

	if strings.TrimSpace(pctx.WorkDir) != "" {
		if err := os.MkdirAll(pctx.WorkDir, 0o755); err != nil {
			return PreprocessResult{}, fmt.Errorf("创建预处理工作目录失败: %w", err)
		}
		cmd.Dir = pctx.WorkDir
	}

	env := os.Environ()
	if pctx.WorkDir != "" {
		env = append(env, "BOXARCHIVE_DATA_DIR="+pctx.WorkDir)
	}
	if pctx.SubID != "" {
		env = append(env, "BOXARCHIVE_SUB_ID="+pctx.SubID)
	}
	if pctx.SubName != "" {
		env = append(env, "BOXARCHIVE_SUB_NAME="+pctx.SubName)
	}
	if pctx.ProfilePath != "" {
		env = append(env, "BOXARCHIVE_PROFILE_PATH="+pctx.ProfilePath)
	}
	cmd.Env = env

	cmd.Stdin = bytes.NewReader(input)
	stdout := &limitedBuffer{limit: maxPreprocessOutputBytes}
	stderr := &limitedBuffer{limit: maxPreprocessStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	start := time.Now()
	err := cmd.Run()
	elapsed := time.Since(start)
	errText := strings.TrimSpace(stderr.String())

	if stdout.overflow {
		return PreprocessResult{Stderr: errText, Duration: elapsed}, fmt.Errorf("预处理输出超过 %d MiB 限制", maxPreprocessOutputBytes>>20)
	}
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		msg := fmt.Sprintf("预处理命令超时（超过 %s）", timeout)
		if errText != "" {
			msg += "\n" + errText
		}
		return PreprocessResult{Stderr: errText, Duration: elapsed}, errors.New(msg)
	}
	if err != nil {
		msg := fmt.Sprintf("预处理命令执行失败: %v", err)
		if errText != "" {
			msg += "\n" + errText
		}
		return PreprocessResult{Stderr: errText, Duration: elapsed}, errors.New(msg)
	}
	outBytes := stdout.Bytes()
	if len(bytes.TrimSpace(outBytes)) == 0 {
		msg := "预处理命令未输出任何内容（stdout 为空）"
		if errText != "" {
			msg += "\n" + errText
		}
		return PreprocessResult{Stderr: errText, Duration: elapsed}, errors.New(msg)
	}
	return PreprocessResult{
		Output:   outBytes,
		Stderr:   errText,
		Duration: elapsed,
	}, nil
}

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return len(p), nil
	}
	rem := b.limit - b.buf.Len()
	if len(p) > rem {
		if rem > 0 {
			_, _ = b.buf.Write(p[:rem])
		}
		b.overflow = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *limitedBuffer) String() string { return b.buf.String() }
