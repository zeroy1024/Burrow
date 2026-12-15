package mcpadmin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

// ClientConfigJSON returns the ready-to-paste MCP client configuration snippet
// targeting the given loopback listener host and port.
func ClientConfigJSON(address string) string {
	endpoint := "http://" + address + "/mcp"
	return fmt.Sprintf("{\n  \"mcpServers\": {\n    \"burrow\": {\n      \"url\": %q,\n      \"headers\": {\n        \"Authorization\": \"Bearer <YOUR_SECRET_KEY>\"\n      }\n    }\n  }\n}", endpoint)
}

// AuditTimings breaks an operation's wall-clock duration into approval wait
// time and actual processing time.
type AuditTimings struct {
	Approval       string        `json:"approval,omitempty"`
	Waiting        bool          `json:"waiting"`
	ApprovalWait   time.Duration `json:"approvalWaitNs"`
	ProcessingTime time.Duration `json:"processingTimeNs"`
}

// ComputeAuditTimings computes approval state, wait duration, and execution
// processing time from op's timeline relative to now (used when op is still running).
func ComputeAuditTimings(op Operation, now time.Time) AuditTimings {
	waiting := op.Status == "waiting_user"
	var approval string
	var started time.Time
	var waited time.Duration
	for _, event := range op.Timeline {
		if event.Approval == "" {
			continue
		}
		approval = event.Approval
		if event.Approval == "pending" {
			started = event.At
		} else if !started.IsZero() {
			waited += max(0, event.At.Sub(started))
			started = time.Time{}
		}
	}
	if approval == "" {
		return AuditTimings{Waiting: waiting}
	}
	end := op.FinishedAt
	if end.IsZero() {
		end = now
	}
	if !started.IsZero() {
		if waiting {
			waited += max(0, end.Sub(started))
		} else {
			approval = ""
		}
	}
	return AuditTimings{
		Approval:       approval,
		Waiting:        waiting,
		ApprovalWait:   waited,
		ProcessingTime: max(0, end.Sub(op.StartedAt)-waited),
	}
}

// DeduplicateFileEvents keeps the latest event per (side, path) preserving
// first-seen ordering so audit detail drawers render one row per file.
func DeduplicateFileEvents(files []FileEvent) []FileEvent {
	if len(files) == 0 {
		return nil
	}
	latest := make(map[string]int, len(files))
	summaries := make([]FileEvent, 0, len(files))
	for _, f := range files {
		key := f.Side + "\x00" + f.Path
		if i, ok := latest[key]; ok {
			summaries[i] = f
		} else {
			latest[key] = len(summaries)
			summaries = append(summaries, f)
		}
	}
	return summaries
}

// PolicyHitEvidence holds rule-match details extracted from an MCP JSON-RPC /
// SSE error response envelope.
type PolicyHitEvidence struct {
	PolicyID string `json:"policyId"`
	Version  int    `json:"version"`
	Rule     string `json:"rule"`
	Action   string `json:"action"`
	Matched  string `json:"matched,omitempty"`
	Context  string `json:"context,omitempty"`
	Via      string `json:"via,omitempty"`
	Fallback string `json:"fallback,omitempty"`
}

// ParsedAuditPayload holds the decoded, client-ready projection of an MCP
// audit payload (pretty-printed request/response JSON, truncation metadata,
// extracted ssh_exec command/stdout/stderr, and policy-hit match evidence).
type ParsedAuditPayload struct {
	PayloadSaved      bool                `json:"payloadSaved"`
	ResponseSaved     bool                `json:"responseSaved"`
	ResponseTruncated bool                `json:"responseTruncated"`
	FileBodyOmitted   bool                `json:"fileBodyOmitted"`
	RequestJSON       string              `json:"requestJson"`
	ResponseJSON      string              `json:"responseJson"`
	CommandText       string              `json:"commandText,omitempty"`
	Stdout            string              `json:"stdout,omitempty"`
	Stderr            string              `json:"stderr,omitempty"`
	HitEvidence       []PolicyHitEvidence `json:"hitEvidence,omitempty"`
}

// ParseAuditPayload decodes raw MCP audit request/response JSON and optional
// captured JSON-RPC/SSE payload envelopes into a client-ready structure.
func ParseAuditPayload(op Operation, payload *AuditPayload) (ParsedAuditPayload, error) {
	pretty := func(value []byte) (string, error) {
		if len(value) == 0 {
			return "", nil
		}
		var formatted bytes.Buffer
		if err := json.Indent(&formatted, value, "", "  "); err != nil {
			return "", err
		}
		return formatted.String(), nil
	}

	out := ParsedAuditPayload{}
	request, response := op.Request, op.Result
	if payload != nil {
		out.PayloadSaved = true
		request, response = payload.Request, payload.Response
		out.ResponseSaved = payload.Response != nil
	}
	var err error
	if out.RequestJSON, err = pretty(request); err != nil {
		return out, err
	}
	if out.ResponseJSON, err = pretty(response); err != nil {
		return out, err
	}
	if out.ResponseSaved {
		var metadata struct {
			Truncated bool `json:"capture_truncated"`
		}
		if err := json.Unmarshal(response, &metadata); err != nil {
			return out, err
		}
		out.ResponseTruncated = metadata.Truncated
	}
	out.FileBodyOmitted = out.PayloadSaved && (op.Action == "files_read" || op.Action == "files_write")

	isCommand := op.Action == "ssh_exec"
	if isCommand && payload != nil {
		var envelope map[string]any
		if err := json.Unmarshal(request, &envelope); err != nil {
			return out, err
		}
		if params, ok := envelope["params"].(map[string]any); ok {
			if arguments, ok := params["arguments"].(map[string]any); ok {
				out.CommandText, _ = arguments["command"].(string)
			}
		}
	}

	if out.ResponseSaved && isCommand {
		type toolResult struct {
			StructuredContent struct {
				Stdout string `json:"stdout"`
				Stderr string `json:"stderr"`
				Error  struct {
					Hits []struct {
						PolicyID string `json:"policy_id"`
						Version  int    `json:"policy_version"`
						Rule     string `json:"rule"`
						Action   string `json:"action"`
						Matched  string `json:"matched"`
						Context  string `json:"context"`
						Via      string `json:"via"`
						Fallback string `json:"fallback"`
					} `json:"hits"`
				} `json:"error"`
			} `json:"structuredContent"`
		}
		var envelope struct {
			Data struct {
				Result    *toolResult `json:"result"`
				SSEEvents []struct {
					Result *toolResult `json:"result"`
				} `json:"sse_events"`
			} `json:"data"`
		}
		if err := json.Unmarshal(response, &envelope); err != nil {
			return out, err
		}
		applyResult := func(result *toolResult) {
			if result == nil {
				return
			}
			content := result.StructuredContent
			out.Stdout, out.Stderr = content.Stdout, content.Stderr
			for _, ev := range content.Error.Hits {
				out.HitEvidence = append(out.HitEvidence, PolicyHitEvidence{
					PolicyID: ev.PolicyID,
					Version:  ev.Version,
					Rule:     ev.Rule,
					Action:   ev.Action,
					Matched:  ev.Matched,
					Context:  ev.Context,
					Via:      ev.Via,
					Fallback: ev.Fallback,
				})
			}
		}
		applyResult(envelope.Data.Result)
		for _, event := range envelope.Data.SSEEvents {
			applyResult(event.Result)
		}
	}
	return out, nil
}
