package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
)

const MaxAuditResponse = 4 << 20

func decodeAuditJSON(data []byte, value *any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return errors.New("MCP audit payload has trailing JSON data")
	}
	return nil
}

type inboundAudit struct {
	op      store.MCPOperation
	managed atomic.Bool
	secret  string
}

func redactAuditKey(value []byte, secret string) []byte {
	return bytes.ReplaceAll(value, []byte(secret), []byte(errcode.Key("messageAccessKeyHidden").String()))
}

// auditValue never receives HTTP headers or SDK request extras. File bodies are
// omitted, while commands and their bounded stdout/stderr remain inspectable.
func auditValue(value any, tool string, request bool) any {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			sensitive := strings.ToLower(strings.ReplaceAll(key, "_", ""))
			credential := sensitive == "authorization" || sensitive == "secretkey" || sensitive == "password" ||
				sensitive == "passphrase" || sensitive == "privatekey" || sensitive == "token" || sensitive == "apikey" || sensitive == "secret"
			if credential {
				v[key] = errcode.Key("messageAuthenticationInformationHidden").String()
				continue
			}
			fileBody := key == "text" && (request && tool == "files_write" || !request && tool == "files_read")
			if fileBody {
				if text, ok := child.(string); ok {
					v["omitted_text_bytes"] = len(text)
				}
				delete(v, key)
				v["file_body_omitted"] = true
				continue
			}
			// StructuredContent contains the same tool result as the encoded text
			// content. Keep one copy, including the file-body omission markers.
			if key == "content" && v["structuredContent"] != nil {
				delete(v, key)
				v["duplicate_content_omitted"] = true
				continue
			}
			v[key] = auditValue(child, tool, request)
		}
	case []any:
		for i, child := range v {
			v[i] = auditValue(child, tool, request)
		}
	}
	return value
}

func auditRequestValue(value any) any {
	if batch, ok := value.([]any); ok {
		for i, message := range batch {
			batch[i] = auditRequestValue(message)
		}
		return batch
	}
	tool := ""
	if message, ok := value.(map[string]any); ok && message["method"] == "tools/call" {
		if params, ok := message["params"].(map[string]any); ok {
			tool, _ = params["name"].(string)
		}
	}
	// Only an RPC envelope determines the tool. Nested argument objects cannot
	// redefine the scope used to omit file text.
	return auditValue(value, tool, true)
}

// BeginAudit records even invalid or rejected envelopes before dispatch.
func (c *Caller) BeginAudit(ctx context.Context, methodName string, raw []byte, readFailed bool) (*Request, error) {
	s := c.service
	var request any
	valid := !readFailed && decodeAuditJSON(raw, &request) == nil
	_, isBatch := request.([]any)
	method, tool := "", ""
	if object, ok := request.(map[string]any); ok {
		method, _ = object["method"].(string)
		if params, ok := object["params"].(map[string]any); ok && method == "tools/call" {
			tool, _ = params["name"].(string)
		}
	}
	action := "mcp." + method
	if method == "" || len(method) > 128 {
		action = "mcp.invalid_request"
	}
	if method == "tools/call" && tool != "" && len(tool) <= 128 {
		action = tool
	}
	const maxNonToolAuditRequest = 64 << 10
	if !valid {
		request = map[string]any{"http_method": methodName, "body_bytes": len(raw), "body_omitted": errcode.Key("messageTheRequestBodyIsNotValidJsonOrExceedsTheSizeLimit").String()}
	} else if method != "tools/call" && len(raw) > maxNonToolAuditRequest {
		request = map[string]any{"method": method, "body_bytes": len(raw), "body_omitted": errcode.Key("messageTheRequestBodyIsNotValidJsonOrExceedsTheSizeLimit").String()}
	}
	requestJSON, err := json.Marshal(auditRequestValue(request))
	if err != nil {
		return nil, ErrAuditEncoding
	}
	secret, key := c.secret, c.key
	requestJSON = redactAuditKey(requestJSON, secret)
	op := store.MCPOperation{ID: rand.Text(), KeyID: key.ID, KeyName: key.Name, Action: action,
		Status: "running", StartedAt: time.Now().UTC()}
	op.Timeline = []store.MCPEvent{{Stage: "accepted", At: op.StartedAt}}
	auditCtx, auditCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	err = s.Store.MCPBeginWithPayload(auditCtx, op, store.MCPAuditPayload{Request: requestJSON})
	auditCancel()
	if err != nil {
		s.storageFault(err)
		if method == "tools/call" && strings.HasPrefix(tool, "tasks_") {
			// Task recovery still enforces ownership when audit writes are blocked.
			return &Request{caller: c, tool: tool}, nil
		}
		return nil, ErrAuditStorage
	}
	s.Changed()
	entry := &inboundAudit{op: op, secret: secret}
	return &Request{caller: c, audit: entry, tool: tool, batch: isBatch}, nil
}

type Response struct {
	Status                              int
	StatusText                          string
	Body                                []byte
	Bytes                               int64
	Truncated, WriteFailed, EventStream bool
}

// FinishAudit stores a bounded, redacted response. An executed tool has
// already finalized its own operation, including any policy hits.
func (r *Request) FinishAudit(ctx context.Context, response Response) {
	entry := r.audit
	if entry == nil {
		return
	}
	s, op, tool := r.caller.service, entry.op, r.tool
	var body any
	if !response.Truncated && decodeAuditJSON(response.Body, &body) == nil {
		body = auditValue(body, tool, false)
	} else if response.Truncated {
		body = map[string]any{"body_omitted": errcode.Key("messageTheResponseExceedsTheAuditSizeLimitItsIncompleteBodyWasNotSaved").String()}
	} else if response.EventStream {
		events := []any{}
		for _, line := range bytes.Split(response.Body, []byte("\n")) {
			if !bytes.HasPrefix(line, []byte("data:")) {
				continue
			}
			var event any
			if decodeAuditJSON(bytes.TrimSpace(line[5:]), &event) == nil {
				events = append(events, auditValue(event, tool, false))
			}
		}
		body = map[string]any{"sse_events": events}
	} else if len(response.Body) > 0 {
		body = map[string]any{"text": string(response.Body)}
	}
	responseJSON, encodeErr := json.Marshal(map[string]any{
		"http_status": response.Status, "data": body, "response_bytes": response.Bytes,
		"capture_truncated": response.Truncated,
		"write_failed":      response.WriteFailed,
	})
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	if encodeErr != nil {
		s.storageFault(encodeErr)
		return
	}
	responseJSON = redactAuditKey(responseJSON, entry.secret)
	if !entry.managed.Load() {
		op.FinishedAt, op.Status = time.Now().UTC(), "completed"
		if response.Status >= 400 {
			op.Status, op.ErrorCode, op.Error = "failed", "protocol_error", response.StatusText
		}
		if object, ok := body.(map[string]any); ok && object["error"] != nil {
			op.Status, op.ErrorCode = "failed", "protocol_error"
			op.Error = errcode.Key("messageTheMcpProtocolRequestFailedSeeResponseDetails").String()
		}
		if object, ok := body.(map[string]any); ok {
			if result, ok := object["result"].(map[string]any); ok && result["isError"] == true {
				op.Status, op.ErrorCode, op.Error = "failed", "tool_error", errcode.Key("messageTheToolRequestFailedSeeResponseDetails").String()
			}
		}
		op.Timeline = append(op.Timeline, store.MCPEvent{Stage: op.Status, At: op.FinishedAt, Detail: op.Error})
		if err := s.Store.MCPFinish(finishCtx, op); err != nil {
			s.storageFault(err)
			return
		}
	}
	if err := s.Store.MCPUpdatePayload(finishCtx, op.ID, store.MCPAuditPayload{Response: responseJSON}); err != nil {
		s.storageFault(err)
		return
	}
	s.Changed()
}
