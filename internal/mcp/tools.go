package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	mcpapp "github.com/zeroy1024/Burrow/internal/app/mcp"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

func protocolServer(version string, request *mcpapp.Request, requestContext context.Context) *mcp.Server {
	// Stateless requests create an ephemeral per-request server and never push
	// tool list changes; disable listChanged so SEP-2575 clients do not open
	// long-lived subscriptions/listen SSE streams.
	server := mcp.NewServer(&mcp.Implementation{Name: "Burrow", Version: version}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{
			Tools: &mcp.ToolCapabilities{ListChanged: false},
		},
	})
	visible := request.Tools()
	handle := func(ctx context.Context, name string, arguments json.RawMessage) (*mcp.CallToolResult, error) {
		// Legacy stateless MCP sessions do not inherit a dropped POST's
		// cancellation. A synchronous Burrow operation still belongs to that
		// HTTP call; Enqueue explicitly detaches an accepted background task.
		ctx, cancel := context.WithCancel(ctx)
		stopHTTP := context.AfterFunc(requestContext, cancel)
		defer stopHTTP()
		defer cancel()
		if requestContext.Err() != nil {
			cancel()
		}
		result, err := request.Call(ctx, name, arguments)
		if err != nil {
			detail := map[string]any{"code": mcpapp.ErrorCode(err), "message": err.Error()}
			var failure *mcpapp.Failure
			if errors.As(err, &failure) && len(failure.Hits) > 0 {
				detail["hits"], detail["hint"] = agentHits(failure), errcode.Key("mcpInterceptionHint").String()
			}
			result["error"] = detail
		}
		data, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			return nil, fmt.Errorf("encode MCP result: %w", marshalErr)
		}
		return &mcp.CallToolResult{IsError: err != nil, Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}, StructuredContent: result}, nil
	}
	for _, toolName := range visible {
		server.AddTool(&mcp.Tool{Name: toolName, Description: toolDescription(toolName), InputSchema: toolSchema(toolName)}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return handle(ctx, toolName, req.Params.Arguments)
		})
	}
	// Keep all SDK discovery variants consistent by registering only visible
	// tools, while routing direct calls to hidden/unknown tools through audit.
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" {
				params := req.(*mcp.CallToolRequest).Params
				if !slices.Contains(visible, params.Name) {
					return handle(ctx, params.Name, params.Arguments)
				}
			}
			return next(ctx, method, req)
		}
	})
	return server
}

// Policies guard against mistakes rather than isolate the agent, so the hit
// explains what to change without encouraging a workaround.
func agentHits(failure *mcpapp.Failure) []map[string]any {
	hits := make([]map[string]any, 0, len(failure.Hits))
	for i, h := range failure.Hits {
		hit := map[string]any{"policy_id": h.PolicyID, "policy_name": h.Name, "policy_version": h.Version,
			"category": h.Category, "rule": h.Rule, "action": h.Action}
		if i < len(failure.Matches) {
			m := failure.Matches[i]
			hit["matched"] = m.Text
			if m.Context != "" && m.Context != m.Text {
				hit["context"] = m.Context
			}
			if m.Via != "" {
				hit["via"] = m.Via
			}
			if m.Fallback != "" {
				hit["fallback"] = m.Fallback
			}
		}
		hits = append(hits, hit)
	}
	return hits
}

func toolDescription(name string) string {
	return map[string]string{
		"connections_list": "List connections authorized to this key, with stable IDs; never returns credentials. Equivalent SSH/SFTP profiles are shown once. Use files_read, files_write and ssh_exec flags to choose operations: SSH connections can provide SFTP file tools. Explicit protocol filters retain original profile IDs. SSH connections include os (linux, darwin, windows or other), os_name and arch once known, and shell for Windows.",
		"ssh_exec":         "Run one non-PTY command in the remote user's default shell (check connections_list os and, on Windows, shell). stdout, stderr and exit_code are separate; cancellation never reruns the command.",
		"files_list":       "List one remote directory with bounded pagination; symlinks are not traversed.",
		"files_stat":       "Read remote entry metadata without following symlinks.",
		"files_read":       "Read a bounded UTF-8 text range from a remote regular file.",
		"files_write":      "Atomically create or replace one UTF-8 text file. mode must be create or replace.",
		"files_upload":     "Queue an upload from an authorized absolute local path; returns a recoverable task ID.",
		"files_download":   "Queue a download into an authorized absolute local directory; returns a recoverable task ID.",
		"tasks_list":       "List only this key's persistent background tasks.",
		"tasks_get":        "Read one task owned by this key.",
		"tasks_cancel":     "Request cancellation of one owned task; remote effects already committed are preserved.",
	}[name]
}

func toolSchema(name string) map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, arg := range mcpapp.Arguments(name) {
		field := map[string]any{"type": arg.Type}
		switch {
		case arg.Name == "timeout_seconds":
			field["description"] = fmt.Sprintf("Execution timeout in seconds; default %d, maximum %d. Zero uses the default.",
				int(mcpapp.DefaultExecTimeout/time.Second), int(mcpapp.MaxExecTimeout/time.Second))
		case name == "files_read" && arg.Name == "offset":
			field["minimum"] = 0
			field["description"] = "Byte offset at a UTF-8 character boundary. Defaults to the start of the file."
		case name == "files_read" && arg.Name == "length":
			field["minimum"], field["maximum"] = 0, mcpapp.MaxText
			field["description"] = "Maximum bytes to return, rounded down to whole UTF-8 characters. Zero uses the default of 65536 bytes."
		}
		props[arg.Name] = field
		if arg.Required {
			required = append(required, arg.Name)
		}
	}
	return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
}
