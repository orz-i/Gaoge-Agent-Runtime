package sqlite_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type controlTestApprovalPolicy struct{}

func (controlTestApprovalPolicy) Name() string { return "requires-approval" }
func (controlTestApprovalPolicy) Approval(context.Context, plugin.ToolInvocation) (plugin.ApprovalRequirement, error) {
	return plugin.ApprovalRequired, nil
}

type controlTestModel struct{ marker string }

func (m controlTestModel) Generate(_ context.Context, request model.Request) (model.Response, error) {
	if err := appendMarker(m.marker, "model"); err != nil {
		return model.Response{}, err
	}
	toolMessages := 0
	for _, msg := range request.Messages {
		if msg.Role == model.RoleTool {
			toolMessages++
		}
	}
	if toolMessages >= 2 {
		return model.Response{Content: "finished", Usage: &model.Usage{InputTokens: 2, OutputTokens: 1}}, nil
	}
	return model.Response{
		ToolCalls: []tools.Call{
			{ID: "first-call", ToolKey: "publish", Arguments: json.RawMessage(`{"order":1}`)},
			{ID: "second-call", ToolKey: "publish", Arguments: json.RawMessage(`{"order":2}`)},
		}, Usage: &model.Usage{InputTokens: 2, OutputTokens: 1},
	}, nil
}

func appendMarker(path, value string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintln(file, value); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}
