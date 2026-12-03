package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

// bedrockClient talks to the Bedrock Converse API.
type bedrockClient struct {
	provider Provider
	client   *bedrockruntime.Client
}

func newBedrockClient(p Provider) (*bedrockClient, error) {
	region, _ := p.Settings["region"].(string)
	opts := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(region)}
	if p.Secrets.AccessKey != "" && p.Secrets.SecretKey != "" {
		opts = append(opts, awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			p.Secrets.AccessKey, p.Secrets.SecretKey, p.Secrets.SessionToken,
		)))
	}
	cfg, err := awsconfig.LoadDefaultConfig(context.Background(), opts...)
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	return &bedrockClient{provider: p, client: bedrockruntime.NewFromConfig(cfg)}, nil
}

func (c *bedrockClient) Generate(ctx context.Context, req Request) (*Response, error) {
	msgs := []types.Message{}
	for _, m := range req.Messages {
		switch m.Role {
		case "assistant":
			blocks := []types.ContentBlock{}
			if m.Content != "" {
				blocks = append(blocks, &types.ContentBlockMemberText{Value: m.Content})
			}
			for _, tc := range m.ToolCalls {
				var input any = map[string]any{}
				if tc.Arguments != "" {
					_ = json.Unmarshal([]byte(tc.Arguments), &input)
				}
				blocks = append(blocks, &types.ContentBlockMemberToolUse{Value: types.ToolUseBlock{
					ToolUseId: aws.String(tc.ID),
					Name:      aws.String(tc.Name),
					Input:     document.NewLazyDocument(input),
				}})
			}
			msgs = append(msgs, types.Message{Role: types.ConversationRoleAssistant, Content: blocks})
		case "tool":
			blocks := []types.ContentBlock{&types.ContentBlockMemberToolResult{Value: types.ToolResultBlock{
				ToolUseId: aws.String(m.ToolCallID),
				Content: []types.ToolResultContentBlock{
					&types.ToolResultContentBlockMemberText{Value: m.Content},
				},
			}}}
			msgs = append(msgs, types.Message{Role: types.ConversationRoleUser, Content: blocks})
		default:
			msgs = append(msgs, types.Message{
				Role:    types.ConversationRoleUser,
				Content: []types.ContentBlock{&types.ContentBlockMemberText{Value: m.Content}},
			})
		}
	}

	input := &bedrockruntime.ConverseInput{
		ModelId:  aws.String(req.Model),
		Messages: msgs,
	}
	if req.System != "" {
		input.System = []types.SystemContentBlock{&types.SystemContentBlockMemberText{Value: req.System}}
	}
	inference := &types.InferenceConfiguration{}
	changed := false
	if req.MaxTokens > 0 {
		inference.MaxTokens = aws.Int32(int32(req.MaxTokens))
		changed = true
	}
	if req.Temperature != nil {
		inference.Temperature = aws.Float32(float32(*req.Temperature))
		changed = true
	}
	if changed {
		input.InferenceConfig = inference
	}
	if len(req.Tools) > 0 {
		tools := make([]types.Tool, 0, len(req.Tools))
		for _, t := range req.Tools {
			var schema any = map[string]any{"type": "object", "properties": map[string]any{}}
			if len(t.Parameters) > 0 {
				_ = json.Unmarshal(t.Parameters, &schema)
			}
			tools = append(tools, &types.ToolMemberToolSpec{Value: types.ToolSpecification{
				Name:        aws.String(t.Name),
				Description: aws.String(t.Description),
				InputSchema: &types.ToolInputSchemaMemberJson{Value: document.NewLazyDocument(schema)},
			}})
		}
		input.ToolConfig = &types.ToolConfiguration{Tools: tools}
	}

	out, err := c.client.Converse(ctx, input)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "security token") || strings.Contains(strings.ToLower(err.Error()), "credential") {
			return nil, fmt.Errorf("AWS credentials not configured: %w", err)
		}
		return nil, err
	}

	text := ""
	calls := []ToolCall{}
	if msg, ok := out.Output.(*types.ConverseOutputMemberMessage); ok {
		for _, block := range msg.Value.Content {
			switch b := block.(type) {
			case *types.ContentBlockMemberText:
				text += b.Value
			case *types.ContentBlockMemberToolUse:
				inputJSON, _ := json.Marshal(b.Value.Input)
				calls = append(calls, ToolCall{
					ID:        aws.ToString(b.Value.ToolUseId),
					Name:      aws.ToString(b.Value.Name),
					Arguments: string(inputJSON),
				})
			}
		}
	}
	resp := &Response{
		Text:       text,
		ToolCalls:  calls,
		StopReason: string(out.StopReason),
		Message:    Message{Role: "assistant", Content: text, ToolCalls: calls},
	}
	if out.Usage != nil {
		resp.Usage = Usage{
			InputTokens:  int(aws.ToInt32(out.Usage.InputTokens)),
			OutputTokens: int(aws.ToInt32(out.Usage.OutputTokens)),
			TotalTokens:  int(aws.ToInt32(out.Usage.TotalTokens)),
		}
	}
	return resp, nil
}
