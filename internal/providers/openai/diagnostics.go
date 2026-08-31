package openai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/lilith/li/internal/logx"
	"github.com/lilith/li/internal/providers"
	"github.com/lilith/li/internal/providers/commandcode"
)

func (c *Client) reportProviderError(req Request, err error) error {
	if err == nil || errors.Is(err, context.Canceled) || logx.IsReported(err) {
		return err
	}
	component := "provider"
	jsonValues := map[string]any{"request": req}
	metadata := map[string]any{
		"provider_id": req.Provider.ID,
		"transport":   string(req.Provider.Transport),
		"model":       req.Model,
		"stream":      req.Stream,
	}
	inspections := map[string]logx.JSONInspection{}

	if req.Provider.Transport == providers.TransportCommandCode || req.Provider.ID == commandcode.ID {
		component = "provider.commandcode"
		jsonValues["request"] = buildCommandCodeEnvelope(req)
		var diag *commandCodeDiagnosticError
		if errors.As(err, &diag) && diag != nil {
			for key, value := range diag.trace.Metadata {
				metadata[key] = value
			}
			for key, value := range diag.trace.Inspections {
				inspections[key] = value
			}
		}
	}

	_, writeErr := logx.RecordError(c.Dir, logx.ErrorReport{
		Component:   component,
		Operation:   "stream",
		Err:         err,
		Message:     safeProviderDiagnosticMessage(req.Provider, err),
		Metadata:    metadata,
		JSONValues:  jsonValues,
		Inspections: inspections,
	})
	if writeErr != nil {
		return err
	}
	return logx.MarkReported(err)
}

func safeProviderDiagnosticMessage(provider providers.Provider, err error) string {
	if err == nil {
		return "error del proveedor"
	}
	message := strings.TrimSpace(err.Error())
	low := strings.ToLower(message)
	switch {
	case strings.Contains(message, "argumentos JSON incompletos"):
		return message
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "stream del proveedor terminado antes de una frontera terminal"
	case strings.Contains(low, "stream sin actividad") || strings.Contains(low, "respuesta del modelo sin actividad"):
		return message
	case strings.Contains(low, "network is unreachable") || strings.Contains(low, "connection reset") || strings.Contains(low, "connection refused") || strings.Contains(low, "no such host"):
		return message
	case strings.Contains(low, "requiere una api key") || strings.Contains(low, "no hay credencial") || strings.Contains(low, "no hay api key") || strings.Contains(low, "oauth"):
		return logx.SafeErrorText(message)
	case strings.HasPrefix(message, "HTTP "):
		if status := leadingHTTPStatus(message); status != 0 {
			name := strings.TrimSpace(provider.Name)
			if name == "" {
				name = strings.TrimSpace(provider.ID)
			}
			if name == "" {
				name = "proveedor"
			}
			return fmt.Sprintf("HTTP %d devuelto por %s; contenido de la respuesta omitido", status, name)
		}
	case strings.HasPrefix(message, "Command Code:"):
		return "Command Code reportó un evento de error; contenido textual omitido"
	}
	return "error devuelto por el proveedor; contenido textual omitido"
}

func leadingHTTPStatus(message string) int {
	message = strings.TrimSpace(message)
	if !strings.HasPrefix(message, "HTTP ") {
		return 0
	}
	rest := strings.TrimSpace(strings.TrimPrefix(message, "HTTP "))
	end := strings.IndexByte(rest, ' ')
	if end >= 0 {
		rest = rest[:end]
	}
	status, _ := strconv.Atoi(rest)
	return status
}
