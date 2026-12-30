package webserver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const (
	// mcpBatchMaxCommands bounds one batch so a single request cannot monopolize
	// a device for an unbounded time.
	mcpBatchMaxCommands = 50
	// mcpBatchMaxDelayMs bounds a single step delay so a batch cannot park a
	// device on purpose for the whole tool timeout.
	mcpBatchMaxDelayMs = 10000
	// mcpBatchMaxOutputBytes bounds every step's captured output; UI dumps are
	// large and 50 of them would swamp the client.
	mcpBatchMaxOutputBytes = 4096
)

// mcpToolDispatcher runs one MCP tool from inside another tool. The handlers are
// the same ones registered on the server, so a batch step gets the same presence,
// read-only and timeout enforcement as a direct call.
type mcpToolDispatcher struct {
	gate     *mcpToolGate
	handlers map[string]server.ToolHandlerFunc
}

// blocked reports whether a tool cannot be a batch step: presence tools change
// the session the batch itself depends on, and nesting batches would multiply
// the step budget.
func (d mcpToolDispatcher) blocked(name string) bool {
	return name == "batch_commands" || d.gate.isSkipped(name)
}

// mcpBatchStep is one tool call inside batch_commands.
type mcpBatchStep struct {
	Tool      string         `json:"tool"`
	Arguments map[string]any `json:"arguments,omitempty"`
	DelayMs   int            `json:"delay_ms,omitempty"`
}

// mcpBatchStepResult reports what one step returned so a caller can inspect the
// intermediate screens without a second round trip.
type mcpBatchStepResult struct {
	Tool    string `json:"tool"`
	Output  string `json:"output,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
}

// validate checks that a step can run without executing any device operation,
// so a batch validates every step before the first one starts.
func (d mcpToolDispatcher) validate(sessionID string, step mcpBatchStep) error {
	if step.Tool == "" {
		return errors.New("each batch command needs a tool name")
	}
	if d.blocked(step.Tool) {
		return fmt.Errorf("tool %q cannot run inside batch_commands", step.Tool)
	}
	if _, ok := d.handlers[step.Tool]; !ok {
		return fmt.Errorf("unknown tool %q", step.Tool)
	}
	if value, ok := step.Arguments[argSessionID]; ok {
		if stepSession, _ := value.(string); stepSession != sessionID {
			return errors.New("a batch step cannot use another session_id")
		}
	}
	return nil
}

// dispatch runs one step through the registered handler with the batch session
// injected, so callers only pass the session once.
func (d mcpToolDispatcher) dispatch(ctx context.Context, sessionID string, step mcpBatchStep) (*mcp.CallToolResult, error) {
	if err := d.validate(sessionID, step); err != nil {
		return nil, err
	}
	handler := d.handlers[step.Tool]
	args := make(map[string]any, len(step.Arguments)+1)
	for key, value := range step.Arguments {
		args[key] = value
	}
	if _, ok := args[argSessionID]; !ok {
		args[argSessionID] = sessionID
	}
	sub := mcp.CallToolRequest{Params: mcp.CallToolParams{Name: step.Tool, Arguments: args}}
	return d.gate.middleware()(handler)(ctx, sub)
}

func mcpBatchCommandsHandler(ctx context.Context, req mcp.CallToolRequest, dispatcher mcpToolDispatcher) (*mcp.CallToolResult, error) {
	sessionID, _ := req.GetArguments()[argSessionID].(string)
	rawSteps, ok := req.GetArguments()["commands"].([]any)
	if !ok || len(rawSteps) == 0 {
		return nil, errors.New("commands must be a non-empty array of {tool, arguments} steps")
	}
	if len(rawSteps) > mcpBatchMaxCommands {
		return nil, fmt.Errorf("commands has %d steps; the maximum is %d", len(rawSteps), mcpBatchMaxCommands)
	}
	defaultDelayMs := 0
	if ms, ok := req.GetArguments()["delayMs"].(float64); ok && ms > 0 {
		defaultDelayMs = int(ms)
	}
	if defaultDelayMs > mcpBatchMaxDelayMs {
		return nil, fmt.Errorf("delayMs exceeds the %d ms limit", mcpBatchMaxDelayMs)
	}

	results := make([]mcpBatchStepResult, 0, len(rawSteps))
	// fail reports the partial progress as an error result, so a stopped batch
	// is never mistaken for a completed one.
	fail := func(completed int, step mcpBatchStep, message string) *mcp.CallToolResult {
		results = append(results, mcpBatchStepResult{Tool: step.Tool, Output: message, IsError: true})
		result, err := mcp.NewToolResultJSON(map[string]any{
			"completed":   completed,
			"failed_step": completed + 1,
			"error":       message,
			"results":     results,
		})
		if err != nil || result == nil {
			return mcp.NewToolResultError(message)
		}
		result.IsError = true
		return result
	}

	steps := make([]mcpBatchStep, 0, len(rawSteps))
	for i, raw := range rawSteps {
		step, err := parseMCPBatchStep(raw)
		if err != nil {
			return nil, fmt.Errorf("command %d: %w", i+1, err)
		}
		if err := dispatcher.validate(sessionID, step); err != nil {
			return nil, fmt.Errorf("command %d: %w", i+1, err)
		}
		steps = append(steps, step)
	}

	for i, step := range steps {
		delay := step.DelayMs
		if delay <= 0 {
			delay = defaultDelayMs
		}
		if i > 0 && delay > 0 {
			select {
			case <-time.After(time.Duration(delay) * time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		result, err := dispatcher.dispatch(ctx, sessionID, step)
		if err != nil {
			return fail(i, step, err.Error()), nil
		}
		text, failed := mcpResultText(result)
		if failed {
			return fail(i, step, text), nil
		}
		results = append(results, mcpBatchStepResult{Tool: step.Tool, Output: text})
	}
	return mcp.NewToolResultJSON(map[string]any{
		"completed": len(results),
		"results":   results,
	})
}

func parseMCPBatchStep(raw any) (mcpBatchStep, error) {
	object, ok := raw.(map[string]any)
	if !ok {
		return mcpBatchStep{}, errors.New("expected an object with tool and arguments")
	}
	step := mcpBatchStep{}
	step.Tool, _ = object["tool"].(string)
	if args, ok := object["arguments"].(map[string]any); ok {
		step.Arguments = args
	}
	if ms, ok := object["delayMs"].(float64); ok && ms > 0 {
		if int(ms) > mcpBatchMaxDelayMs {
			return mcpBatchStep{}, fmt.Errorf("delayMs exceeds the %d ms limit", mcpBatchMaxDelayMs)
		}
		step.DelayMs = int(ms)
	}
	if step.Tool == "" {
		return mcpBatchStep{}, errors.New("tool is required")
	}
	return step, nil
}

// mcpResultText flattens a tool result into its text payloads, notes image
// payloads it cannot inline, and bounds the size a batch captures.
func mcpResultText(result *mcp.CallToolResult) (string, bool) {
	if result == nil {
		return "", true
	}
	text := ""
	images := 0
	for _, content := range result.Content {
		switch value := content.(type) {
		case mcp.TextContent:
			if text != "" {
				text += "\n"
			}
			text += value.Text
		case mcp.ImageContent:
			images++
		}
	}
	if images > 0 {
		if text != "" {
			text += "\n"
		}
		text += fmt.Sprintf("[%d image content omitted; call screenshot directly for image output]", images)
	}
	if text == "" {
		return fmt.Sprintf("%d content item(s)", len(result.Content)), result.IsError
	}
	if len(text) > mcpBatchMaxOutputBytes {
		text = text[:mcpBatchMaxOutputBytes] + "...[truncated]"
	}
	return text, result.IsError
}
