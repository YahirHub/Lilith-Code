package tools

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var (
	tagPattern    = regexp.MustCompile(`(?s)<(script|style)[^>]*>.*?</(script|style)>`)
	anyTagPattern = regexp.MustCompile(`<[^>]+>`)
	blankPattern  = regexp.MustCompile(`\n{3,}`)
)

func init() {
	register(Definition{
		Name:          "webfetch",
		Description:   "Fetch a URL and return its content. format text/markdown returns extracted readable text; format html returns the raw HTML. Useful for online documentation and pages the model cannot otherwise see.",
		PromptSnippet: "Fetch public documentation or web text from a URL",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url":     map[string]any{"type": "string", "description": "Full http(s) URL."},
				"format":  map[string]any{"type": "string", "enum": []string{"text", "markdown", "html"}, "description": "Output format (default text). html returns the raw page source."},
				"timeout": map[string]any{"type": "integer", "description": "Optional request timeout in seconds (default 30)."},
			},
			"required": []string{"url"},
		},
		Run: func(ctx context.Context, args map[string]any, _ Env) (string, error) {
			url := strings.TrimSpace(str(args, "url"))
			if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
				return "", fmt.Errorf("invalid URL: %s", url)
			}
			timeout := 30 * time.Second
			if secs := intArg(args, "timeout", 0); secs > 0 {
				timeout = time.Duration(secs) * time.Second
			}
			runCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			req, err := http.NewRequestWithContext(runCtx, http.MethodGet, url, nil)
			if err != nil {
				return "", err
			}
			req.Header.Set("User-Agent", "lilith-cli")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return "", err
			}
			defer resp.Body.Close()
			if resp.StatusCode >= 400 {
				return "", fmt.Errorf("HTTP %d", resp.StatusCode)
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, MaxFileBytes))
			if err != nil {
				return "", err
			}
			text := string(body)
			if str(args, "format") == "html" {
				return text, nil
			}
			if strings.Contains(resp.Header.Get("Content-Type"), "html") {
				text = tagPattern.ReplaceAllString(text, " ")
				text = anyTagPattern.ReplaceAllString(text, " ")
			}
			text = blankPattern.ReplaceAllString(strings.TrimSpace(text), "\n\n")
			return text, nil
		},
	})
}
