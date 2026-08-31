package tools

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/lilith/li/internal/logx"
)

// RecordArgumentDecodeError records malformed tool arguments without persisting
// their values. Callers that decode function.arguments before Execute use this
// so provider/parser failures still land in ~/.li/errors.
func RecordArgumentDecodeError(configDir, name, raw string, decodeErr error) {
	if strings.TrimSpace(configDir) == "" || decodeErr == nil {
		return
	}
	_, _ = logx.RecordError(configDir, logx.ErrorReport{
		Component: "tool",
		Operation: strings.TrimSpace(name) + ".decode_arguments",
		Err:       decodeErr,
		Message:   "argumentos JSON inválidos para " + strings.TrimSpace(name) + ": " + decodeErr.Error(),
		Metadata:  map[string]any{"tool": name},
		RawJSON:   map[string][]byte{"arguments": []byte(raw)},
	})
}

func recordToolDiagnostic(name string, args map[string]any, env Env, output string, runErr error) {
	if strings.TrimSpace(env.ConfigDir) == "" || errors.Is(runErr, context.Canceled) {
		return
	}
	message := ""
	metadata := map[string]any{"tool": name}

	if runErr != nil {
		message = runErr.Error()
	} else if strings.HasPrefix(strings.ToLower(strings.TrimSpace(output)), "error:") {
		message = strings.TrimSpace(output)
	} else if strings.EqualFold(strings.TrimSpace(name), "run_terminal_command") {
		exitCode, timedOut, failed := terminalFailureSummary(output)
		if !failed {
			return
		}
		metadata["exit_code"] = exitCode
		metadata["timed_out"] = timedOut
		if timedOut {
			message = "run_terminal_command terminó por timeout"
		} else {
			message = fmt.Sprintf("run_terminal_command terminó con exit_code %d", exitCode)
		}
	} else {
		return
	}

	_, _ = logx.RecordError(env.ConfigDir, logx.ErrorReport{
		Component:  "tool",
		Operation:  name,
		Err:        runErr,
		Message:    message,
		Metadata:   metadata,
		JSONValues: map[string]any{"arguments": args},
	})
}

func terminalFailureSummary(output string) (exitCode int, timedOut bool, failed bool) {
	exitCode = 0
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.EqualFold(line, "timeout: yes") {
			timedOut = true
			failed = true
			continue
		}
		if !strings.HasPrefix(strings.ToLower(line), "exit_code:") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(strings.ToLower(line), "exit_code:"))
		if code, err := strconv.Atoi(value); err == nil {
			exitCode = code
			if code != 0 {
				failed = true
			}
		}
	}
	return exitCode, timedOut, failed
}
