package mcpbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
)

// JSONPayload returns structuredContent when present and non-null, otherwise
// falls back to the first text block containing a valid JSON object or array.
func JSONPayload(r *mcp.CallToolResult) (json.RawMessage, error) {
	if r == nil {
		return nil, errors.New("empty tool result")
	}
	trimmed := bytes.TrimSpace(r.RawStructuredContent)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		return trimmed, nil
	}
	for _, block := range r.Content {
		text, ok := mcp.AsTextContent(block)
		if !ok {
			continue
		}
		candidate := bytes.TrimSpace([]byte(text.Text))
		if len(candidate) == 0 {
			continue
		}
		if (candidate[0] == '{' || candidate[0] == '[') && json.Valid(candidate) {
			return candidate, nil
		}
	}
	return nil, errors.New("no JSON payload in MCP tool result")
}

// FirstImage returns the first image content block's base64 data and MIME type.
func FirstImage(r *mcp.CallToolResult) (data string, mimeType string, ok bool) {
	if r == nil {
		return "", "", false
	}
	for _, block := range r.Content {
		if img, ok := mcp.AsImageContent(block); ok && img.Data != "" {
			return img.Data, img.MIMEType, true
		}
	}
	return "", "", false
}

// TextSummary joins all text content blocks for diagnostics or error messages.
func TextSummary(r *mcp.CallToolResult) string {
	if r == nil {
		return ""
	}
	parts := make([]string, 0, len(r.Content))
	for _, block := range r.Content {
		if text, ok := mcp.AsTextContent(block); ok && strings.TrimSpace(text.Text) != "" {
			parts = append(parts, strings.TrimSpace(text.Text))
		}
	}
	return strings.Join(parts, "\n")
}
