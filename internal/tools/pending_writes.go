package tools

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// Pending writes: when a legacy `write` call arrives carrying its complete
// content but Lilith will not execute it directly (see InterceptLegacyWrite),
// the payload is stashed here under a short confirm-XXXX code instead of being
// discarded. The model then calls the confirm_write tool with that code and
// Lilith materializes the file from the stash, so the content is generated
// exactly once. Entries live only in process memory, are single-use, and
// expire quickly; nothing is persisted to disk.

const (
	pendingWriteTTL        = 30 * time.Minute
	maxPendingWrites       = 32
	maxPendingStashedBytes = 32 << 20
	confirmCodeLength      = 6
)

// confirmCodeAlphabet avoids visually ambiguous characters (0/O, 1/l/I).
const confirmCodeAlphabet = "23456789abcdefghjkmnpqrstuvwxyz"

type pendingWrite struct {
	Code          string
	Root          string
	Rel           string
	Full          string
	Content       []byte
	SHA256        string
	Overwrite     bool
	ExistingBytes int64
	CreatedAt     time.Time
}

// stashedMessage is the tool result returned for a stashed legacy write. The
// STASHED: prefix is the stable marker the TUI's guided recovery keys on.
func (e *pendingWrite) stashedMessage() string {
	if e.Overwrite {
		return fmt.Sprintf("STASHED: your content for %s was saved as %s (%d bytes, sha256 %s). The target already exists (%d bytes) and was NOT modified. Call the confirm_write tool with code %q to replace it with the stashed content — the code itself is the confirmation, so do not send the content again. Codes are single-use and expire after 30 minutes.", e.Rel, e.Code, len(e.Content), e.SHA256, e.ExistingBytes, e.Code)
	}
	return fmt.Sprintf("STASHED: your content for %s was saved as %s (%d bytes, sha256 %s) and nothing was written yet. Call the confirm_write tool with code %q to create the file with exactly this content — do not send the content again. Codes are single-use and expire after 30 minutes.", e.Rel, e.Code, len(e.Content), e.SHA256, e.Code)
}

var pendingWrites = struct {
	sync.Mutex
	byCode     map[string]*pendingWrite
	totalBytes int
}{byCode: map[string]*pendingWrite{}}

func newConfirmCode() (string, error) {
	buf := make([]byte, confirmCodeLength)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("confirm-")
	for _, c := range buf {
		b.WriteByte(confirmCodeAlphabet[int(c)%len(confirmCodeAlphabet)])
	}
	return b.String(), nil
}

// normalizeConfirmCode accepts the code with or without the "confirm-"
// prefix, in any case, so a model that echoes only the suffix still works.
func normalizeConfirmCode(raw string) string {
	code := strings.ToLower(strings.TrimSpace(raw))
	code = strings.Trim(code, "\"'`")
	if code == "" {
		return ""
	}
	if !strings.HasPrefix(code, "confirm-") {
		code = "confirm-" + code
	}
	return code
}

func prunePendingWritesLocked(now time.Time) {
	for code, entry := range pendingWrites.byCode {
		if now.Sub(entry.CreatedAt) > pendingWriteTTL {
			pendingWrites.totalBytes -= len(entry.Content)
			delete(pendingWrites.byCode, code)
		}
	}
}

// StashPendingWrite stores content as a pending write for rel under root and
// returns the entry with its freshly minted confirmation code. overwrite
// records whether the target existed at stash time; the distinction is
// enforced again at confirmation time.
func StashPendingWrite(root, rel string, content []byte, overwrite bool) (*pendingWrite, error) {
	if len(content) == 0 {
		return nil, errors.New("cannot stash an empty write payload")
	}
	if len(content) > MaxNativeWriteBytes {
		return nil, fmt.Errorf("payload is %d bytes; at most %d bytes (1 MiB) can be stashed per write", len(content), MaxNativeWriteBytes)
	}
	full, err := resolve(root, rel)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(content)
	entry := &pendingWrite{
		Root:      root,
		Rel:       rel,
		Full:      full,
		Content:   append([]byte(nil), content...),
		SHA256:    hex.EncodeToString(sum[:]),
		Overwrite: overwrite,
		CreatedAt: time.Now(),
	}
	if overwrite {
		if info, statErr := os.Stat(full); statErr == nil {
			entry.ExistingBytes = info.Size()
		}
	}

	pendingWrites.Lock()
	defer pendingWrites.Unlock()
	prunePendingWritesLocked(entry.CreatedAt)
	for len(pendingWrites.byCode) >= maxPendingWrites || pendingWrites.totalBytes+len(content) > maxPendingStashedBytes {
		// Evict the oldest entry so a fresh stash never deadlocks the flow.
		var oldest *pendingWrite
		for _, candidate := range pendingWrites.byCode {
			if oldest == nil || candidate.CreatedAt.Before(oldest.CreatedAt) {
				oldest = candidate
			}
		}
		if oldest == nil {
			break
		}
		pendingWrites.totalBytes -= len(oldest.Content)
		delete(pendingWrites.byCode, oldest.Code)
	}
	for {
		code, err := newConfirmCode()
		if err != nil {
			return nil, err
		}
		if _, taken := pendingWrites.byCode[code]; taken {
			continue
		}
		entry.Code = code
		break
	}
	pendingWrites.byCode[entry.Code] = entry
	pendingWrites.totalBytes += len(content)
	return entry, nil
}

// ConfirmPendingWrite materializes a stashed write. Expected failure modes
// (unknown or expired code, target created in the meantime, project root
// mismatch) are returned as actionable result text with a nil error, matching
// the guidance style of the other file tools. The code is claimed only once
// the write is actually attempted, and stays single-use from that point.
func ConfirmPendingWrite(ctx context.Context, root, rawCode string) (string, error) {
	code := normalizeConfirmCode(rawCode)
	if code == "" {
		return "CONFIRM_INVALID: provide the confirm-XXXX code from the STASHED tool result.", nil
	}

	pendingWrites.Lock()
	entry, ok := pendingWrites.byCode[code]
	expired := ok && time.Since(entry.CreatedAt) > pendingWriteTTL
	if expired {
		pendingWrites.totalBytes -= len(entry.Content)
		delete(pendingWrites.byCode, code)
	}
	pendingWrites.Unlock()
	if expired {
		return fmt.Sprintf("CONFIRM_EXPIRED: %s is no longer valid (codes expire after 30 minutes). Re-send the content with write.", code), nil
	}
	if !ok {
		return fmt.Sprintf("CONFIRM_NOT_FOUND: %s is not a pending write code (unknown, already used, or expired). Re-send the content with write if the file is still needed.", code), nil
	}

	// The stash is bound to the project root it was created under; refuse to
	// materialize it from a different project.
	full, err := resolve(root, entry.Rel)
	if err != nil {
		return "", err
	}
	if full != entry.Full {
		return fmt.Sprintf("CONFIRM_ROOT_MISMATCH: %s was stashed for %s under a different project root and cannot be confirmed here. Re-send the content with write.", code, entry.Rel), nil
	}

	// Claim the entry before touching disk so the code stays single-use even
	// if two confirmations race.
	pendingWrites.Lock()
	current, stillThere := pendingWrites.byCode[code]
	claimed := stillThere && current == entry
	if claimed {
		delete(pendingWrites.byCode, code)
		pendingWrites.totalBytes -= len(entry.Content)
	}
	pendingWrites.Unlock()
	if !claimed {
		return fmt.Sprintf("CONFIRM_NOT_FOUND: %s was already used or expired.", code), nil
	}

	mu := lockFile(entry.Full)
	mu.Lock()
	defer mu.Unlock()

	var report fileWriteReport
	action := "created"
	if entry.Overwrite {
		action = "replaced"
		report, err = atomicWriteFile(ctx, entry.Full, entry.Content, 0o644)
	} else {
		report, err = atomicCreateFile(ctx, entry.Full, entry.Content, 0o644)
		if errors.Is(err, os.ErrExist) {
			return fmt.Sprintf("CONFIRM_TARGET_EXISTS: %s appeared after the content was stashed as %s, so nothing was overwritten. Read it first; if replacement is intended, use write with the full content.", entry.Rel, code), nil
		}
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("CONFIRMED %s\n%s", code, formatWriteReport(action, entry.Rel, len(entry.Content), report.Bytes, report)), nil
}

// resetPendingWritesForTest clears the registry; used by package tests.
func resetPendingWritesForTest() {
	pendingWrites.Lock()
	defer pendingWrites.Unlock()
	pendingWrites.byCode = map[string]*pendingWrite{}
	pendingWrites.totalBytes = 0
}

func init() {
	register(Definition{
		Name: "confirm_write",
		Description: "Materialize a file whose content Lilith stashed from an earlier blocked write call. When a tool result starts with STASHED and gives a confirm-XXXX code, call this tool with that code instead of sending the file content again: the stashed bytes are written verbatim. " +
			"Codes are single-use and expire after 30 minutes. A create stash never overwrites a file that appeared in the meantime; a replace stash overwrites exactly the target it names.",
		PromptSnippet: "Write a previously stashed file by its confirm-XXXX code",
		PromptGuidelines: []string{
			"When a tool result says STASHED and gives a confirm-XXXX code, call confirm_write with that code instead of re-sending the content.",
		},
		Mutating: true,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"code": map[string]any{
					"type":        "string",
					"description": "The confirm-XXXX code from the STASHED tool result.",
				},
			},
			"required": []string{"code"},
		},
		Run: func(ctx context.Context, args map[string]any, env Env) (string, error) {
			return ConfirmPendingWrite(ctx, env.Root, str(args, "code"))
		},
	})
}
