package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/ifnodoraemon/openDataAnalysis/config"
	"github.com/ifnodoraemon/openDataAnalysis/internal/jsoncontract"
	"github.com/ifnodoraemon/openDataAnalysis/tools"
)

type geminiRequest struct {
	SystemInstruction *geminiContent  `json:"systemInstruction,omitempty"`
	Contents          []geminiContent `json:"contents"`
	Tools             []geminiTool    `json:"tools,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text             string                  `json:"text,omitempty"`
	InlineData       *geminiInlineData       `json:"inlineData,omitempty"`
	FunctionCall     *geminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionResponse `json:"functionResponse,omitempty"`
	ThoughtSignature string                  `json:"thoughtSignature,omitempty"`
}

type geminiInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiFunctionCall struct {
	Name string                 `json:"name"`
	Args map[string]interface{} `json:"args"`
}

type geminiFunctionResponse struct {
	Name     string                 `json:"name"`
	Response map[string]interface{} `json:"response"`
}

type geminiTool struct {
	FunctionDeclarations []geminiFunctionDeclaration `json:"functionDeclarations"`
}

type geminiFunctionDeclaration struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type geminiResponse struct {
	Candidates    []geminiCandidate `json:"candidates"`
	UsageMetadata geminiUsage       `json:"usageMetadata"`
}

type geminiUsage struct {
	PromptTokenCount     int `json:"promptTokenCount"`
	CandidatesTokenCount int `json:"candidatesTokenCount"`
	TotalTokenCount      int `json:"totalTokenCount"`
}

type geminiCandidate struct {
	Content      geminiContent `json:"content"`
	FinishReason string        `json:"finishReason"`
}

func appendGeminiContent(contents []geminiContent, item geminiContent) []geminiContent {
	if len(item.Parts) == 0 {
		return contents
	}
	if item.Role == "user" && len(contents) > 0 && contents[len(contents)-1].Role == "user" {
		contents[len(contents)-1].Parts = append(contents[len(contents)-1].Parts, item.Parts...)
		return contents
	}
	return append(contents, item)
}

func buildGoogleRequest(model string, bundle *PromptBundle, toolSpecs []tools.ToolSpec) (geminiRequest, error) {
	req := geminiRequest{
		Contents: []geminiContent{},
	}

	if bundle.Policy != "" || bundle.PolicyAppendix != "" {
		systemText := bundle.Policy
		if bundle.PolicyAppendix != "" {
			systemText += "\n\n## Delegate Additional Constraints\n" + bundle.PolicyAppendix
		}
		req.SystemInstruction = &geminiContent{
			Role:  "user",
			Parts: []geminiPart{{Text: systemText}},
		}
	}

	toolNames := make(map[string]string)
	// Runtime context precedes history and uses the same transport wrapper as
	// the OpenAI/Anthropic providers, merging adjacent user-role entries.
	for _, c := range bundle.RuntimeContext {
		req.Contents = appendGeminiContent(req.Contents, geminiContent{
			Role:  "user",
			Parts: geminiParts(fmt.Sprintf("[runtime_context role=%s name=%s]\n%s", runtimeContextTransportRole(c), c.Name, c.Content), c.Parts),
		})
	}
	for _, h := range bundle.History {
		if h.Role == LLMRoleUser {
			req.Contents = appendGeminiContent(req.Contents, geminiContent{
				Role:  "user",
				Parts: geminiParts(h.Content, h.Parts),
			})
		} else if h.Role == LLMRoleAssistant {
			parts := make([]geminiPart, 0, len(h.ToolCalls)+1)
			if strings.TrimSpace(h.Content) != "" {
				parts = append(parts, geminiPart{Text: h.Content})
			}
			if len(h.ToolCalls) > 0 {
				for _, tc := range h.ToolCalls {
					// A call whose arguments the model emitted malformed is kept
					// in history with the runtime's structured failure next to
					// it. Replaying it must not fail the request, so the
					// unparsable arguments travel as an empty object.
					var args map[string]interface{}
					if err := jsoncontract.Decode([]byte(tc.Function.Arguments), &args); err != nil {
						args = map[string]interface{}{}
					}
					toolNames[tc.ID] = tc.Function.Name
					parts = append(parts, geminiPart{FunctionCall: &geminiFunctionCall{
						Name: tc.Function.Name,
						Args: args,
					}, ThoughtSignature: tc.Function.ThoughtSignature})
				}
			}
			if len(parts) > 0 {
				req.Contents = appendGeminiContent(req.Contents, geminiContent{
					Role:  "model",
					Parts: parts,
				})
			}
		} else if h.Role == LLMRoleTool {
			var response map[string]interface{}
			if err := jsoncontract.Decode([]byte(h.Content), &response); err != nil || response == nil {
				response = map[string]interface{}{"result": h.Content}
			}
			toolName := h.ToolCallName
			if strings.TrimSpace(toolName) != toolName {
				return geminiRequest{}, fmt.Errorf("Google request tool result %s has a padded tool name", h.ToolCallID)
			}
			if toolName == "" {
				toolName = toolNames[h.ToolCallID]
			}
			if toolName == "" {
				return geminiRequest{}, fmt.Errorf("Google request cannot match tool result %s to a tool name", h.ToolCallID)
			}
			req.Contents = appendGeminiContent(req.Contents, geminiContent{
				Role:  "user",
				Parts: []geminiPart{{FunctionResponse: &geminiFunctionResponse{Name: toolName, Response: response}}},
			})
		}
	}
	// The task travels last, matching the OpenAI and Anthropic assembly: the
	// current instruction stays closest to the request.
	if bundle.Task != "" {
		req.Contents = appendGeminiContent(req.Contents, geminiContent{Role: "user", Parts: []geminiPart{{Text: bundle.Task}}})
	}

	if len(toolSpecs) > 0 {
		tool := geminiTool{
			FunctionDeclarations: []geminiFunctionDeclaration{},
		}
		for _, ts := range toolSpecs {
			parameters, err := StripAdditionalProperties(ts.Function.Parameters)
			if err != nil {
				return geminiRequest{}, fmt.Errorf("Google tool %s schema: %w", ts.Function.Name, err)
			}
			tool.FunctionDeclarations = append(tool.FunctionDeclarations, geminiFunctionDeclaration{
				Name:        ts.Function.Name,
				Description: ts.Function.Description,
				Parameters:  parameters,
			})
		}
		req.Tools = []geminiTool{tool}
	}

	return req, nil
}

func (l *LLMClient) chatGoogle(ctx context.Context, bundle *PromptBundle, toolSpecs []tools.ToolSpec) (*LLMResponse, error) {
	req, err := buildGoogleRequest(l.model, bundle, toolSpecs)
	if err != nil {
		return nil, err
	}

	reqBytes, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to serialize Google request: %w", err)
	}
	log.Printf("Gemini request model=%s contents=%d tools=%d", l.model, len(req.Contents), len(toolSpecs))

	endpoint, err := googleGenerateContentEndpoint(l.model)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(reqBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if apiKey := config.Cfg.LLMAPIKey; apiKey != "" {
		httpReq.Header.Set("x-goog-api-key", apiKey)
	}

	resp, err := l.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxLLMResponseBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read Google response: %w", err)
	}
	if len(respBytes) > maxLLMResponseBodyBytes {
		return nil, fmt.Errorf("Google response body exceeds %d bytes limit", maxLLMResponseBodyBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &httpStatusError{Operation: "Google API error", StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(respBytes))}
	}

	var gResp geminiResponse
	if err := jsoncontract.Validate(respBytes); err != nil {
		return nil, fmt.Errorf("failed to validate Google response: %w", err)
	}
	if err := json.Unmarshal(respBytes, &gResp); err != nil {
		return nil, err
	}

	if len(gResp.Candidates) == 0 {
		return nil, fmt.Errorf("Google API returned no candidates")
	}

	candidate := gResp.Candidates[0]
	// A non-STOP finish reason (e.g. MAX_TOKENS) with usable content should
	// not discard an otherwise valid partial response.
	if candidate.FinishReason != "STOP" {
		log.Printf("Gemini finish_reason=%s parts=%d", candidate.FinishReason, len(candidate.Content.Parts))
		if len(candidate.Content.Parts) == 0 {
			return nil, fmt.Errorf("Google API did not complete normally: finish_reason=%s", candidate.FinishReason)
		}
	}
	llmResp := &LLMResponse{
		Choices: []LLMChoice{{Index: 0}},
		Usage:   LLMUsage{PromptTokens: gResp.UsageMetadata.PromptTokenCount, CompletionTokens: gResp.UsageMetadata.CandidatesTokenCount, TotalTokens: gResp.UsageMetadata.TotalTokenCount},
	}

	msg := LLMMessage{Role: LLMRoleAssistant}
	for _, part := range candidate.Content.Parts {
		if part.Text != "" {
			msg.Content += part.Text
		}
		if part.FunctionCall != nil {
			argsBytes, err := json.Marshal(part.FunctionCall.Args)
			if err != nil {
				return nil, fmt.Errorf("failed to serialize Google tool call %s arguments: %w", part.FunctionCall.Name, err)
			}
			msg.ToolCalls = append(msg.ToolCalls, LLMToolCall{
				ID:   "call_" + uuid.New().String(),
				Type: "function",
				Function: LLMFunctionCall{
					Name:             part.FunctionCall.Name,
					Arguments:        string(argsBytes),
					ThoughtSignature: part.ThoughtSignature,
				},
			})
		}
	}
	llmResp.Choices[0].Message = msg

	if len(msg.ToolCalls) > 0 {
		llmResp.Choices[0].FinishReason = "tool_calls"
	} else {
		llmResp.Choices[0].FinishReason = "stop"
	}

	return llmResp, nil
}

func googleGenerateContentEndpoint(model string) (string, error) {
	if config.Cfg == nil {
		return "", fmt.Errorf("LLM config is not initialized")
	}
	base := config.Cfg.LLMAPIEndpoint
	if base == "" {
		return "", fmt.Errorf("LLM_API_ENDPOINT not configured")
	}
	// The API key travels in the x-goog-api-key header, never in the URL:
	// transport errors echo the full URL, which would leak the secret into logs.
	base = strings.ReplaceAll(base, "{model}", url.PathEscape(model))
	parsed, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("invalid Google API endpoint: %w", err)
	}
	if parsed.Query().Get("key") != "" {
		return "", fmt.Errorf("LLM_API_ENDPOINT must not carry the API key in a query parameter; use the LLM_API_KEY config instead")
	}
	return parsed.String(), nil
}

// geminiParts renders one payload unit as Gemini parts. Images travel inline so
// the request stays a single round trip.
func geminiParts(text string, parts []MessagePart) []geminiPart {
	payload := payloadParts(text, parts)
	out := make([]geminiPart, 0, len(payload))
	for _, part := range payload {
		if part.Kind == MessagePartImage {
			out = append(out, geminiPart{InlineData: &geminiInlineData{
				MimeType: part.MIME,
				Data:     base64.StdEncoding.EncodeToString(part.Data),
			}})
			continue
		}
		out = append(out, geminiPart{Text: part.Text})
	}
	return out
}
