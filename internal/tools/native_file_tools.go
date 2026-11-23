package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type writeFileParameters struct {
	Type       string              `json:"type"`
	Properties writeFileProperties `json:"properties"`
	Required   []string            `json:"required"`
}

type writeFileProperties struct {
	Path           map[string]any `json:"path"`
	ExpectedSHA256 map[string]any `json:"expected_sha256"`
	Content        map[string]any `json:"content"`
}

func newWriteFileParameters() writeFileParameters {
	return writeFileParameters{
		Type: "object",
		Properties: writeFileProperties{
			Path: map[string]any{
				"type":        "string",
				"description": "Target path. Emit this argument first so Lilith can inspect the destination before a large content body is streamed.",
			},
			ExpectedSHA256: map[string]any{
				"type":        "string",
				"description": "Optional SHA-256 of the existing file. When supplied, the write is rejected if the file changed since it was read.",
			},
			Content: map[string]any{
				"type":        "string",
				"description": "Complete final content. Maximum 1,048,576 bytes (1 MiB) per call. The write is native and atomic; do not wrap it in shell commands, heredocs or base64.",
			},
		},
		Required: []string{"path", "content"},
	}
}

type appendFileParameters struct {
	Type       string               `json:"type"`
	Properties appendFileProperties `json:"properties"`
	Required   []string             `json:"required"`
}

type appendFileProperties struct {
	Path            map[string]any `json:"path"`
	CreateIfMissing map[string]any `json:"create_if_missing"`
	ExpectedSHA256  map[string]any `json:"expected_sha256"`
	Content         map[string]any `json:"content"`
}

func newAppendFileParameters() appendFileParameters {
	return appendFileParameters{
		Type: "object",
		Properties: appendFileProperties{
			Path: map[string]any{
				"type":        "string",
				"description": "Target path. Relative paths resolve against the project root.",
			},
			CreateIfMissing: map[string]any{
				"type":        "boolean",
				"description": "Create the file when absent. Defaults to true. Set false when absence should be treated as an error.",
			},
			ExpectedSHA256: map[string]any{
				"type":        "string",
				"description": "Optional SHA-256 of the current file. Rejects the append if another process changed it.",
			},
			Content: map[string]any{
				"type":        "string",
				"description": "Text to append byte-for-byte. Maximum 1,048,576 bytes (1 MiB) per call; the resulting file may be at most 67,108,864 bytes (64 MiB). append_file does not insert a newline, so include required leading/trailing line breaks in content. For long reports, append one complete section per call.",
			},
		},
		Required: []string{"path", "content"},
	}
}

func init() {
	register(Definition{
		Name: "write",
		Description: "Write a file with the given content, creating parent directories as needed. If the file exists it is replaced atomically; " +
			"if it does not exist it is created. Each call accepts at most 1,048,576 bytes (1 MiB) of content. " +
			"Use edit for small changes to existing files instead of rewriting the whole file.",
		PromptSnippet: "Create or replace a complete file atomically",
		PromptGuidelines: []string{
			"Use write for new files and intentional full-file regeneration; use edit for small changes to existing files.",
			"Never create files with shell heredocs, printf, PowerShell here-strings or base64. Pass the content directly to write.",
		},
		Mutating:   true,
		Parameters: newWriteFileParameters(),
		Run: func(ctx context.Context, args map[string]any, env Env) (string, error) {
			rel := str(args, "path")
			full, err := resolve(env.Root, rel)
			if err != nil {
				return "", err
			}
			content := []byte(str(args, "content"))
			if len(content) > MaxNativeWriteBytes {
				return "", fmt.Errorf("content is %d bytes; write accepts at most %d bytes (1 MiB) per call. Split the content across multiple files or reduce the document size", len(content), MaxNativeWriteBytes)
			}
			mu := lockFile(full)
			mu.Lock()
			defer mu.Unlock()

			expectedSHA := strings.TrimSpace(str(args, "expected_sha256"))
			inspection, err := inspectFile(full, expectedSHA != "")
			if err != nil {
				return "", err
			}
			exists := inspection.Exists
			if exists {
				if err := validateExpectedSHAValue(expectedSHA, inspection.SHA256, rel); err != nil {
					return "", err
				}
			} else if expectedSHA != "" {
				return "", fmt.Errorf("FILE_CHANGED: %s does not exist, but expected_sha256 was supplied. Re-read the path before writing", rel)
			}
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return "", err
			}

			var report fileWriteReport
			if exists {
				report, err = atomicWriteFile(ctx, full, content, 0o644)
			} else {
				report, err = atomicCreateFile(ctx, full, content, 0o644)
				if errors.Is(err, os.ErrExist) && expectedSHA == "" {
					report, err = atomicWriteFile(ctx, full, content, 0o644)
					if err == nil {
						exists = true
					}
				}
			}
			if err != nil {
				return "", err
			}
			action := "created"
			if exists {
				action = "replaced"
			}
			return formatWriteReport(action, rel, len(content), report.Bytes, report), nil
		},
	})
}
