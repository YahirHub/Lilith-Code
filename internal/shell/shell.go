// Package shell runs commands with the host-appropriate interpreter. Windows
// prefers PowerShell for neutral commands, keeps CMD available, and selects
// Bash only for POSIX syntax; Linux, macOS and Termux prefer Bash/sh. A pure-Go
// interpreter remains available as the last POSIX-compatible fallback.
package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/lilith/li/internal/skills"
)

// MaxOutputBytes caps each stream so a runaway command cannot exhaust memory.
const MaxOutputBytes = 256 << 10

// ErrNoShell means no compatible command interpreter is available.
var ErrNoShell = errors.New("no compatible shell is available on this host")

// Request describes one command execution.
type Request struct {
	Command string
	// Dir is the working directory; empty means the current process directory.
	Dir string
	// Timeout applies only when positive. Zero or a negative value means no
	// deadline; the command still stops when the parent context is canceled.
	Timeout time.Duration
	// Shell selects auto, bash, sh, powershell, cmd or portable. Empty means auto.
	Shell string
	// BackgroundOnTimeout changes what a foreground timeout does (OpenCode
	// policy): instead of killing the process, Run detaches it — the command
	// keeps running in the background with its output redirected to log
	// files, and the Result reports Background with the PID and log paths.
	// Only applies to native shells; the portable interpreter runs in
	// process and cannot be detached.
	BackgroundOnTimeout bool
	// DisabledPortable lists portable toolbox commands disabled in the
	// user configuration; their Go handlers are skipped during command
	// resolution (a native executable in PATH still applies). Only used
	// when the portable shell is selected.
	DisabledPortable []string
	// SkillCommands es el registro de comandos aportados por las skills
	// habilitadas. En la shell portable se consulta tras la caja Go; en
	// las shelles nativas la propia herramienta resuelve el primer token
	// de la línea y lo reescribe por el argv absoluto del comando, sin
	// shims ni tocar el PATH. Nil = sin comandos de skill.
	SkillCommands *skills.Registry
	// SkillStdin, cuando no es nil, se consulta antes de ejecutar un
	// comando de skill marcado como consumidor de datos (hoy: la bóveda
	// web) y puede adjuntar un payload por la stdin del proceso. La
	// shell no interpreta el contenido; ver SkillStdinFunc.
	SkillStdin SkillStdinFunc
}

// Result is the structured outcome of a command.
type Result struct {
	Command   string `json:"command"`
	Shell     string `json:"shell"`
	ShellKind string `json:"shellKind"`
	Dir       string `json:"startingCwd"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	ExitCode  int    `json:"exitCode"`
	TimedOut  bool   `json:"timedOut"`
	Canceled  bool   `json:"canceled"`
	// Background reports that the command exceeded its foreground timeout
	// and was detached instead of killed (see Request.BackgroundOnTimeout).
	Background    bool          `json:"background,omitempty"`
	BackgroundPID int           `json:"backgroundPid,omitempty"`
	OutputPath    string        `json:"outputPath,omitempty"`
	StderrPath    string        `json:"stderrPath,omitempty"`
	Duration      time.Duration `json:"-"`
	DurationMs    int64         `json:"durationMs"`
	Truncated     bool          `json:"truncated"`
	// SkillUses lista los comandos de skill ejecutados en esta corrida, en
	// orden de primera aparición: la procedencia visible del resultado.
	SkillUses []SkillUse `json:"skillUses,omitempty"`
}

var nullRedirectPattern = regexp.MustCompile(`(?i)((?:&>>|&>|[0-9]*>>?)\s*)(?:'null'|"null"|null|/dev/null|nul|\$null)([ \t\r\n;|&)]|$)`)

const powershellUTF8Prelude = `[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false); $OutputEncoding = [Console]::OutputEncoding; `

// normalizeNullRedirects prevents a common cross-platform model mistake:
// redirecting output to a literal file named "null" or using another shell's
// null device. The replacement follows the interpreter actually selected.
func normalizeNullRedirects(command, shellKind string) string {
	target := "/dev/null"
	switch shellKind {
	case ShellPowerShell:
		target = "$null"
	case ShellCmd:
		target = "NUL"
	}
	replacement := `${1}` + strings.ReplaceAll(target, "$", "$$") + `${2}`
	for {
		next := nullRedirectPattern.ReplaceAllString(command, replacement)
		if next == command {
			return command
		}
		command = next
	}
}

// Run executes the command with the resolved shell and returns its result.
// A non-zero exit code is not a Go error: it is reported in Result.ExitCode.
func Run(ctx context.Context, req Request) (Result, error) {
	command := strings.TrimSpace(req.Command)
	if command == "" {
		return Result{}, errors.New("comando vacío")
	}
	if err := validateCommandSafety(command); err != nil {
		return Result{}, err
	}
	spec, err := resolveExecutionShell(req.Shell, command)
	if err != nil {
		return Result{}, err
	}
	command = normalizeNullRedirects(command, spec.Kind)

	dir := req.Dir
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return Result{}, err
		}
		dir = wd
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return Result{}, fmt.Errorf("directorio de trabajo inválido: %s", dir)
	}

	runCtx, cancel := withOptionalTimeout(ctx, req.Timeout)
	defer cancel()

	if spec.Kind == ShellPortable {
		start := time.Now()
		disabled := make(map[string]bool, len(req.DisabledPortable))
		for _, name := range req.DisabledPortable {
			disabled[strings.ToLower(strings.TrimSpace(name))] = true
		}
		stdout, stderr, exitCode, skillUses, runErr := runPortable(runCtx, command, dir, disabled, req.SkillCommands, req.SkillStdin)
		elapsed := time.Since(start)
		res := Result{
			Command:    command,
			Shell:      spec.Path,
			ShellKind:  spec.Kind,
			Dir:        dir,
			ExitCode:   exitCode,
			Duration:   elapsed,
			DurationMs: elapsed.Milliseconds(),
			SkillUses:  skillUses,
		}
		res.Stdout, res.Truncated = clip(stdout)
		var truncErr bool
		res.Stderr, truncErr = clip(stderr)
		res.Truncated = res.Truncated || truncErr
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			res.TimedOut = true
			res.ExitCode = -1
			return res, nil
		}
		if errors.Is(runCtx.Err(), context.Canceled) {
			res.Canceled = true
			res.ExitCode = -1
			return res, nil
		}
		if runErr != nil {
			return res, runErr
		}
		return res, nil
	}

	// Comandos de skill en shelles nativas: resolución directa del
	// primer token por la propia herramienta (ver skill_commands.go).
	// La línea original se queda en command —es lo que muestran el
	// resultado y el panel—; la reescrita sólo se ejecuta.
	execCommand := command
	var nativeSkillUses []SkillUse
	if spec.Kind != ShellPortable && req.SkillCommands != nil {
		rewritten, use, failMsg := resolveSkillCommandNative(command, spec.Kind, req.SkillCommands)
		if failMsg != "" {
			return Result{
				Command: command, Shell: spec.Path, ShellKind: spec.Kind,
				Dir: dir, ExitCode: 127, Stderr: failMsg,
			}, nil
		}
		if use != nil {
			execCommand = rewritten
			nativeSkillUses = []SkillUse{*use}
		}
	}

	// Payload por stdin para comandos de skill consumidores (bóveda
	// web): se resuelve ANTES de lanzar la shell —puede implicar un
	// prompt seguro al usuario— y viaja como la stdin del proceso; el
	// binario de la skill, hijo de la shell, la hereda. Nunca se anota
	// en el resultado.
	var stdinPayload []byte
	if len(nativeSkillUses) > 0 && req.SkillStdin != nil && req.SkillCommands != nil {
		if scmd, found := req.SkillCommands.Lookup(nativeSkillUses[0].Name); found && scmd.Vault {
			payload, handled, perr := req.SkillStdin(runCtx, scmd, skillLineArgs(command))
			if perr != nil {
				return Result{
					Command: command, Shell: spec.Path, ShellKind: spec.Kind,
					Dir: dir, ExitCode: 127, Stderr: perr.Error(), SkillUses: nativeSkillUses,
				}, nil
			}
			if handled {
				stdinPayload = payload
			}
		}
	}

	if req.BackgroundOnTimeout {
		return runNativeDetachable(ctx, req, spec, command, execCommand, nativeSkillUses, dir, stdinPayload)
	}

	executionCommand := commandForShell(execCommand, spec.Kind)
	args := append(append([]string{}, spec.Prefix...), executionCommand)
	cmd := exec.CommandContext(runCtx, spec.Path, args...)
	cmd.Dir = dir
	cmd.Stdin = nil
	if stdinPayload != nil {
		cmd.Stdin = bytes.NewReader(stdinPayload)
	}
	// Run the shell in its own process group / job so a cancel (from
	// the TUI, or a timeout) tears down every descendant it spawned. Without
	// this, exec.CommandContext only kills the immediate shell PID and leaves
	// long-running children (npm, tsc, docker, …) orphaned in the background.
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	// Interactive cancellation is a hard stop. After killing the process tree, do not let stale
	// inherited pipes keep the command goroutine around for seconds.
	cmd.WaitDelay = 100 * time.Millisecond

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err = cmd.Run()
	elapsed := time.Since(start)

	res := Result{
		Command:    command,
		Shell:      spec.Path,
		ShellKind:  spec.Kind,
		Dir:        dir,
		Duration:   elapsed,
		DurationMs: elapsed.Milliseconds(),
		SkillUses:  nativeSkillUses,
	}
	res.Stdout, res.Truncated = clip(stdout.Bytes())
	var truncErr bool
	res.Stderr, truncErr = clip(stderr.Bytes())
	res.Truncated = res.Truncated || truncErr

	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.ExitCode = -1
		return res, nil
	}
	if errors.Is(runCtx.Err(), context.Canceled) {
		res.Canceled = true
		res.ExitCode = -1
		return res, nil
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, nil
		}
		return res, err
	}
	return res, nil
}

// PowerShellChainErrorHint returns an actionable correction when a Windows
// PowerShell run died in the parser because the command used POSIX chain
// operators. PowerShell 5.1 reports them as invalid statement separators
// (the message is localized, so the known English and Spanish wordings plus
// the ParserError marker are matched). It returns "" for any other result,
// so callers can append it unconditionally.
func PowerShellChainErrorHint(res Result) string {
	if res.ShellKind != ShellPowerShell || res.ExitCode == 0 {
		return ""
	}
	out := res.Stdout + "\n" + res.Stderr
	separatorComplaint := strings.Contains(out, "is not a valid statement separator") ||
		strings.Contains(out, "no es un separador de instrucciones v\u00e1lido") ||
		strings.Contains(out, "ParserError")
	if !separatorComplaint || !hasPOSIXChainOperators(res.Command) {
		return ""
	}
	return "hint: Windows PowerShell 5.1 does not support the POSIX chain operators && and || (they are not valid statement separators there). Retry the same command with shell=\"portable\" — Lilith's embedded Bash — which supports POSIX syntax; do not repeat it in PowerShell."
}

func commandForShell(command, shellKind string) string {
	if shellKind == ShellPowerShell {
		// Windows PowerShell 5.1 inherits the legacy console code page when its
		// standard streams are redirected. Force BOM-less UTF-8 before running
		// the user's command so Go can decode stdout/stderr without losing
		// accents or supplementary Unicode characters. Keep the user's command
		// last: appending cleanup statements would overwrite PowerShell's native
		// exit-code semantics.
		return powershellUTF8Prelude + command
	}
	return command
}

func withOptionalTimeout(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return parent, func() {}
	}
	return context.WithTimeout(parent, timeout)
}

func clip(b []byte) (string, bool) {
	if len(b) <= MaxOutputBytes {
		return string(b), false
	}
	return string(b[:MaxOutputBytes]) + "\n… salida truncada …", true
}

// runNativeDetachable runs a native-shell command with its output captured
// to log files. If the foreground timeout expires before the command exits,
// the process is NOT killed: it is detached (Background result with PID and
// log paths) and keeps running after Run returns, OpenCode-style. Parent
// context cancellation remains a hard stop and kills the process group.
func runNativeDetachable(ctx context.Context, req Request, spec resolvedShell, displayCommand, execCommand string, skillUses []SkillUse, dir string, stdinPayload []byte) (Result, error) {
	executionCommand := commandForShell(execCommand, spec.Kind)
	args := append(append([]string{}, spec.Prefix...), executionCommand)
	cmd := exec.Command(spec.Path, args...)
	cmd.Dir = dir
	cmd.Stdin = nil
	if stdinPayload != nil {
		cmd.Stdin = bytes.NewReader(stdinPayload)
	}
	configureProcessGroup(cmd)

	outFile, err := os.CreateTemp("", "lilith-shell-out-*.log")
	if err != nil {
		return Result{}, err
	}
	errFile, err := os.CreateTemp("", "lilith-shell-err-*.log")
	if err != nil {
		outFile.Close()
		os.Remove(outFile.Name())
		return Result{}, err
	}
	cmd.Stdout = outFile
	cmd.Stderr = errFile

	start := time.Now()
	if err := cmd.Start(); err != nil {
		outFile.Close()
		errFile.Close()
		os.Remove(outFile.Name())
		os.Remove(errFile.Name())
		return Result{}, err
	}
	waitCh := make(chan error, 1)
	go func() {
		werr := cmd.Wait()
		outFile.Close()
		errFile.Close()
		waitCh <- werr
	}()

	res := Result{
		Command:   displayCommand,
		Shell:     spec.Path,
		ShellKind: spec.Kind,
		Dir:       dir,
		ExitCode:  -1,
		SkillUses: skillUses,
	}
	fillOutput := func() {
		if data, rerr := os.ReadFile(outFile.Name()); rerr == nil {
			res.Stdout, res.Truncated = clip(data)
		}
		if data, rerr := os.ReadFile(errFile.Name()); rerr == nil {
			var tr bool
			res.Stderr, tr = clip(data)
			res.Truncated = res.Truncated || tr
		}
	}
	finish := func(werr error) (Result, error) {
		res.Duration = time.Since(start)
		res.DurationMs = res.Duration.Milliseconds()
		fillOutput()
		os.Remove(outFile.Name())
		os.Remove(errFile.Name())
		if werr != nil {
			var exitErr *exec.ExitError
			if errors.As(werr, &exitErr) {
				res.ExitCode = exitErr.ExitCode()
				return res, nil
			}
			return res, werr
		}
		res.ExitCode = 0
		return res, nil
	}

	var timeoutC <-chan time.Time
	if req.Timeout > 0 {
		timer := time.NewTimer(req.Timeout)
		defer timer.Stop()
		timeoutC = timer.C
	}
	select {
	case werr := <-waitCh:
		return finish(werr)
	case <-ctx.Done():
		_ = killProcessGroup(cmd)
		<-waitCh
		res.Canceled = true
		res.Duration = time.Since(start)
		res.DurationMs = res.Duration.Milliseconds()
		fillOutput()
		os.Remove(outFile.Name())
		os.Remove(errFile.Name())
		return res, nil
	case <-timeoutC:
		// Foreground timeout: detach instead of killing. The wait goroutine
		// keeps ownership of the log files and closes them when the process
		// eventually exits; the files stay on disk for later inspection.
		res.Background = true
		res.BackgroundPID = cmd.Process.Pid
		res.OutputPath = outFile.Name()
		res.StderrPath = errFile.Name()
		res.Duration = time.Since(start)
		res.DurationMs = res.Duration.Milliseconds()
		fillOutput()
		return res, nil
	}
}
