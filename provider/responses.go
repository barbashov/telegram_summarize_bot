package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"
	"telegram_summarize_bot/logger"
)

type responsesClient struct {
	client *openai.Client
	// credMu guards token and accountID, which OAuth mode rewrites before each
	// request while concurrent Complete calls read them.
	credMu             sync.RWMutex
	token              string // mutable for OAuth token injection
	accountID          string // ChatGPT-Account-ID header, set for OAuth mode
	codexClientVersion string // optional OAuth override for the "version" header
}

// setCredentials atomically updates the OAuth token and account ID.
func (c *responsesClient) setCredentials(token, accountID string) {
	c.credMu.Lock()
	defer c.credMu.Unlock()
	c.token = token
	c.accountID = accountID
}

// credentials returns a consistent snapshot of the OAuth token and account ID.
func (c *responsesClient) credentials() (token, accountID string) {
	c.credMu.RLock()
	defer c.credMu.RUnlock()
	return c.token, c.accountID
}

// NewResponsesClient creates an LLMClient using the OpenAI Responses API.
// A non-positive timeout falls back to defaultLLMHTTPTimeout. When a recorder
// is supplied (via WithRecorder), Codex quota headers on responses are captured.
func NewResponsesClient(token, endpoint string, timeout time.Duration, opts ...ClientOption) (LLMClient, error) {
	if timeout <= 0 {
		timeout = defaultLLMHTTPTimeout
	}
	o := applyClientOptions(opts)
	httpClient := DebugHTTPClient(timeout)
	if o.rec != nil {
		httpClient.Transport = &codexRateLimitTransport{inner: httpClient.Transport, rec: o.rec}
	}
	client := openai.NewClient(
		option.WithAPIKey(token),
		option.WithBaseURL(endpoint),
		option.WithHTTPClient(httpClient),
	)

	return &responsesClient{
		client: &client,
		token:  token,
	}, nil
}

func (c *responsesClient) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	token, accountID := c.credentials()
	return c.complete(ctx, req, token, accountID)
}

func (c *responsesClient) complete(ctx context.Context, req CompletionRequest, token, accountID string) (result CompletionResponse, err error) {
	start := time.Now()
	defer func() {
		logger.Debug().Str("operation", req.Operation).Dur("elapsed", time.Since(start)).Int("tokens", result.Usage.TotalTokens).Int("cached_tokens", result.Usage.CachedInputTokens).Bool("success", err == nil).Msg("Responses request completed")
	}()
	// Separate system message as instructions, rest as input
	var instructions string
	var inputItems []responses.ResponseInputItemUnionParam

	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			instructions = m.Content
		case "user", "assistant":
			role := responses.EasyInputMessageRoleUser
			if m.Role == "assistant" {
				role = responses.EasyInputMessageRoleAssistant
			}
			content := buildEasyInputContent(m)
			inputItems = append(inputItems, responses.ResponseInputItemUnionParam{
				OfMessage: &responses.EasyInputMessageParam{
					Role:    role,
					Content: content,
				},
			})
		}
	}

	params := responses.ResponseNewParams{
		Model:        req.Model,
		Store:        openai.Bool(false),
		Instructions: openai.String(instructions),
		Input: responses.ResponseNewParamsInputUnion{
			OfInputItemList: responses.ResponseInputParam(inputItems),
		},
		Text: responses.ResponseTextConfigParam{
			Format: responses.ResponseFormatTextConfigUnionParam{
				OfText: openai.Ptr(shared.NewResponseFormatTextParam()),
			},
		},
	}

	// Use the credentials of this request, including after an OAuth refresh.
	reqOpts := []option.RequestOption{option.WithAPIKey(token)}
	if c.codexClientVersion != "" || accountID != "" {
		// ChatGPT backend requires store=false; rejects max_output_tokens and temperature.
		params.Store = openai.Bool(false)
		version := c.codexClientVersion
		if version == "" {
			version = CodexClientVersion
		}
		reqOpts = append(reqOpts, option.WithHeader(HeaderAccountID, accountID))
		reqOpts = append(reqOpts, option.WithHeader("version", version))
		reqOpts = append(reqOpts, option.WithHeader("originator", CodexOriginator))
		return c.completeStreaming(ctx, params, reqOpts)
	}

	// Standard API supports max_output_tokens and temperature.
	params.MaxOutputTokens = openai.Int(int64(req.MaxTokens))
	params.Temperature = openai.Float(float64(req.Temperature))
	resp, err := c.client.Responses.New(ctx, params, reqOpts...)
	if err != nil {
		return CompletionResponse{}, wrapResponsesError(err)
	}

	return buildResponse(resp)
}

// completeStreaming uses the streaming API (required by ChatGPT backend) and
// collects the final response from the response.completed event.
func (c *responsesClient) completeStreaming(ctx context.Context, params responses.ResponseNewParams, reqOpts []option.RequestOption) (CompletionResponse, error) {
	stream := c.client.Responses.NewStreaming(ctx, params, reqOpts...)
	defer func() { _ = stream.Close() }()

	var finalResp *responses.Response
	var accumulated strings.Builder
	for stream.Next() {
		event := stream.Current()

		switch event.Type {
		case "response.output_text.delta":
			delta := event.AsResponseOutputTextDelta()
			accumulated.WriteString(delta.Delta)
		case "response.completed":
			completed := event.AsResponseCompleted()
			finalResp = &completed.Response
		case "response.failed":
			failed := event.AsResponseFailed()
			finalResp = &failed.Response
		case "response.incomplete":
			incomplete := event.AsResponseIncomplete()
			finalResp = &incomplete.Response
		}
		if finalResp != nil {
			break
		}
	}
	if err := stream.Err(); err != nil {
		return CompletionResponse{}, wrapResponsesError(err)
	}
	if finalResp == nil {
		return CompletionResponse{}, &APIError{
			HTTPStatusCode: 500,
			Message:        "no response.completed event received",
		}
	}

	resp, err := buildResponse(finalResp)
	if err != nil {
		return resp, err
	}

	if resp.Content == "" && accumulated.Len() > 0 {
		resp.Content = accumulated.String()
	}

	return resp, nil
}

func buildResponse(resp *responses.Response) (CompletionResponse, error) {

	text := resp.OutputText()
	finishReason := "stop"
	if resp.Status == "incomplete" {
		finishReason = "length"
	}

	result := CompletionResponse{
		Content:        text,
		FinishReason:   finishReason,
		HTTPStatusCode: 200,
		Usage: TokenUsage{
			PromptTokens:      int(resp.Usage.InputTokens),
			CachedInputTokens: int(resp.Usage.InputTokensDetails.CachedTokens),
			CompletionTokens:  int(resp.Usage.OutputTokens),
			TotalTokens:       int(resp.Usage.TotalTokens),
		},
	}
	if resp.Status == "failed" {
		return result, &APIError{HTTPStatusCode: 500, Message: fmt.Sprintf("response failed (%s)", resp.Error.Code)}
	}
	if resp.Status == "incomplete" && resp.IncompleteDetails.Reason != "" && resp.IncompleteDetails.Reason != "max_output_tokens" {
		return result, &APIError{HTTPStatusCode: 422, Message: fmt.Sprintf("response incomplete (%s)", resp.IncompleteDetails.Reason)}
	}
	return result, nil
}

// buildEasyInputContent returns a text-only string content when no images are
// attached, otherwise a multi-part input list with one input_text part plus
// one input_image part per image (each carrying a base64 data URL).
func buildEasyInputContent(m Message) responses.EasyInputMessageContentUnionParam {
	if len(m.Images) == 0 {
		return responses.EasyInputMessageContentUnionParam{
			OfString: openai.String(m.Content),
		}
	}
	parts := make(responses.ResponseInputMessageContentListParam, 0, len(m.Images)+1)
	if m.Content != "" {
		parts = append(parts, responses.ResponseInputContentParamOfInputText(m.Content))
	}
	for _, img := range m.Images {
		part := responses.ResponseInputContentParamOfInputImage(responses.ResponseInputImageDetailAuto)
		if part.OfInputImage != nil {
			part.OfInputImage.ImageURL = openai.String(dataURI(img))
		}
		parts = append(parts, part)
	}
	return responses.EasyInputMessageContentUnionParam{
		OfInputItemContentList: parts,
	}
}

func wrapResponsesError(err error) error {
	var apiErr *openai.Error
	if errors.As(err, &apiErr) {

		return &APIError{
			HTTPStatusCode: apiErr.StatusCode,
			RetryAfter:     retryAfter(apiErr.Response),
			Message:        "Responses API request rejected",
		}
	}
	return err
}
