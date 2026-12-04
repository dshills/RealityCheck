package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"

	openai "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/packages/param"
	"github.com/openai/openai-go/shared"
)

// openaiProvider implements Provider using the OpenAI SDK, for OpenAI and
// for OpenAI-compatible services such as OpenRouter.
type openaiProvider struct {
	client openai.Client
	model  string
	// name prefixes errors: "openai" or "openrouter".
	name string
	// noTemperature is set once the model rejects a temperature, so later
	// calls (such as the repair attempt) omit it instead of failing first.
	noTemperature atomic.Bool
}

func newOpenAIProvider(model string) (Provider, error) {
	return newOpenAICompatible("openai", "OPENAI_API_KEY", model)
}

// openRouterBaseURL is OpenRouter's OpenAI-compatible API; tests point it at
// a local server.
var openRouterBaseURL = "https://openrouter.ai/api/v1"

// newOpenRouterProvider reaches any OpenRouter model ("vendor/model") through
// its OpenAI-compatible chat completions API. OpenRouter accepts
// max_completion_tokens and silently drops parameters a model does not
// support, such as temperature on reasoning models, so requests are the same
// as OpenAI's.
func newOpenRouterProvider(model string) (Provider, error) {
	return newOpenAICompatible("openrouter", "OPENROUTER_API_KEY", model,
		option.WithBaseURL(openRouterBaseURL),
		// Optional app attribution, shown in OpenRouter's usage pages.
		option.WithHeader("X-OpenRouter-Title", "RealityCheck"),
	)
}

func newOpenAICompatible(name, keyEnv, model string, opts ...option.RequestOption) (Provider, error) {
	apiKey := os.Getenv(keyEnv)
	if apiKey == "" {
		return nil, fmt.Errorf("llm: %s environment variable not set", keyEnv)
	}
	// Retries are made by callWithRetry, for every provider alike.
	client := openai.NewClient(append([]option.RequestOption{option.WithAPIKey(apiKey), option.WithMaxRetries(0)}, opts...)...)
	return &openaiProvider{client: client, model: model, name: name}, nil
}

func (p *openaiProvider) Complete(
	ctx context.Context,
	systemPrompt, userPrompt string,
	maxTokens int,
	temperature float64,
) (string, error) {
	resp, err := p.Generate(ctx, Request{System: systemPrompt, User: userPrompt, MaxTokens: maxTokens, Temperature: temperature})
	return resp.Text, err
}

// openaiParams builds the request parameters. A schema is sent as a strict
// json_schema response format. With markCache, a cache request is sent as
// cache_control markers on content parts, as OpenRouter takes them for the
// models that cache only marked prefixes.
//
// With keyCache, a cache request names a prompt_cache_key, as OpenAI takes
// it: requests sharing a long prefix are routed by it to where that prefix
// is cached, which the batches of one run (§30), each starting with the
// same documents, otherwise often miss.
func openaiParams(model string, req Request, markCache, keyCache bool) (openai.ChatCompletionNewParams, error) {
	params := openai.ChatCompletionNewParams{
		Model:               shared.ChatModel(model),
		MaxCompletionTokens: openai.Int(int64(req.MaxTokens)),
		Temperature:         openai.Float(req.Temperature),
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.SystemMessage(req.System),
			openai.UserMessage(req.User),
		},
	}
	if markCache && req.Cache {
		params.Messages = cacheMarkedMessages(req)
		// OpenRouter keeps requests of one session on the same upstream,
		// where the cache is; by default it groups them by their first
		// messages, which include the inventory and so change whenever the
		// code does. A session named by the cached prefix keeps reruns over
		// changed code on the provider that holds it.
		params.SetExtraFields(map[string]any{"session_id": cacheSession(model, req)})
	}
	if keyCache && req.Cache {
		params.PromptCacheKey = openai.String(cacheSession(model, req))
	}
	if req.Schema != nil {
		schema, err := req.Schema.JSON()
		if err != nil {
			return params, fmt.Errorf("openai: output schema: %w", err)
		}
		params.ResponseFormat = openai.ChatCompletionNewParamsResponseFormatUnion{
			OfJSONSchema: &shared.ResponseFormatJSONSchemaParam{
				JSONSchema: shared.ResponseFormatJSONSchemaJSONSchemaParam{
					Name:   req.Schema.Name,
					Strict: openai.Bool(true),
					Schema: schema,
				},
			},
		}
	}
	return params, nil
}

// cacheMarkedMessages is the system and user messages as content parts,
// with cache_control on the system prompt and on the user prompt's cache
// prefix.
func cacheMarkedMessages(req Request) []openai.ChatCompletionMessageParamUnion {
	marked := func(text string) openai.ChatCompletionContentPartTextParam {
		part := openai.ChatCompletionContentPartTextParam{Text: text}
		part.SetExtraFields(map[string]any{"cache_control": map[string]any{"type": "ephemeral"}})
		return part
	}
	var user []openai.ChatCompletionContentPartUnionParam
	for _, p := range cacheParts(req) {
		if p.marked {
			part := marked(p.text)
			user = append(user, openai.ChatCompletionContentPartUnionParam{OfText: &part})
		} else {
			user = append(user, openai.TextContentPart(p.text))
		}
	}
	return []openai.ChatCompletionMessageParamUnion{
		openai.SystemMessage([]openai.ChatCompletionContentPartTextParam{marked(req.System)}),
		openai.UserMessage(user),
	}
}

// cacheSession names the prompt-cache session of a request: a hash of the
// model and the cached part of the prompt, so it identifies no project.
func cacheSession(model string, req Request) string {
	prefix := ""
	if req.CachePrefix > 0 && req.CachePrefix <= len(req.User) {
		prefix = req.User[:req.CachePrefix]
	}
	sum := sha256.Sum256([]byte(model + "\x00" + req.System + "\x00" + prefix))
	return "realitycheck-" + hex.EncodeToString(sum[:8])
}

// marksCache reports whether requests should carry cache_control markers:
// through OpenRouter to Anthropic models, which cache only a marked prefix.
// OpenAI, Gemini, and most others cache a repeated prefix on their own.
func (p *openaiProvider) marksCache() bool {
	return p.name == "openrouter" && strings.HasPrefix(p.model, "anthropic/")
}

// Generate sends one chat completion request. Reasoning models accept only
// the default temperature; when the API rejects it, the request is retried
// once without one.
func (p *openaiProvider) Generate(ctx context.Context, req Request) (Response, error) {
	params, err := openaiParams(p.model, req, p.marksCache(), p.name == "openai")
	if err != nil {
		return Response{}, err
	}
	if p.noTemperature.Load() {
		params.Temperature = param.Opt[float64]{}
	}
	resp, err := p.client.Chat.Completions.New(ctx, params)
	if err != nil && params.Temperature.Valid() && temperatureRejected(err) {
		p.noTemperature.Store(true)
		params.Temperature = param.Opt[float64]{}
		resp, err = p.client.Chat.Completions.New(ctx, params)
	}
	if err != nil {
		return Response{}, fmt.Errorf("%s: chat.completions.new: %w", p.label(), err)
	}
	return openaiResponse(p.label(), resp)
}

func (p *openaiProvider) label() string {
	if p.name == "" {
		return "openai"
	}
	return p.name
}

// temperatureRejected reports whether err is the model refusing any
// non-default temperature, as reasoning models do. An out-of-range value
// fails with a different code (decimal_above_max_value) and is returned.
func temperatureRejected(err error) bool {
	var apiErr *openai.Error
	return errors.As(err, &apiErr) &&
		apiErr.StatusCode == http.StatusBadRequest &&
		apiErr.Param == "temperature" &&
		(apiErr.Code == "unsupported_value" || apiErr.Code == "unsupported_parameter")
}

// openaiResponse extracts text and truncation. Empty content cut off at the
// token limit is returned as truncated rather than as an error, so Analyze
// can say to raise --max-tokens. name prefixes errors.
func openaiResponse(name string, resp *openai.ChatCompletion) (Response, error) {
	if err := inBandError(resp.RawJSON()); err != nil {
		return Response{}, fmt.Errorf("%s: %w", name, err)
	}
	if len(resp.Choices) == 0 {
		return Response{}, fmt.Errorf("%s: response contained no choices", name)
	}
	choice := resp.Choices[0]
	truncated := choice.FinishReason == "length"
	if choice.Message.Content == "" && !truncated {
		return Response{}, fmt.Errorf("%s: response contained no content", name)
	}
	usage := Usage{
		InputTokens:     resp.Usage.PromptTokens,
		OutputTokens:    resp.Usage.CompletionTokens,
		CacheReadTokens: resp.Usage.PromptTokensDetails.CachedTokens,
	}
	usage.CostUSD, usage.CostKnown = reportedCost(resp.RawJSON())
	usage.CacheWriteTokens = reportedCacheWrites(resp.RawJSON())
	return Response{Text: choice.Message.Content, Truncated: truncated, Usage: usage}, nil
}

// reportedCost reads usage.cost, the charge OpenRouter reports for a call.
// OpenAI reports none.
func reportedCost(raw string) (float64, bool) {
	var body struct {
		Usage struct {
			Cost *float64 `json:"cost"`
		} `json:"usage"`
	}
	if raw == "" || json.Unmarshal([]byte(raw), &body) != nil || body.Usage.Cost == nil {
		return 0, false
	}
	return *body.Usage.Cost, true
}

// modelError is an error carried in a 200 response.
type modelError struct {
	code    any // a number, a string, or nil
	message string
}

func (e *modelError) Error() string {
	if e.code != nil {
		return fmt.Sprintf("model error (code %v): %s", e.code, e.message)
	}
	return "model error: " + e.message
}

// transient reports whether the call is worth repeating: a server-side or
// rate-limit code, or a generation that failed without saying why.
func (e *modelError) transient() bool {
	switch c := e.code.(type) {
	case nil:
		return true
	case float64:
		return c == http.StatusRequestTimeout || c == http.StatusTooManyRequests || c >= 500
	case string:
		n, err := strconv.Atoi(c)
		return err == nil && (n == http.StatusRequestTimeout || n == http.StatusTooManyRequests || n >= 500)
	}
	return false
}

// reportedCacheWrites reads usage.prompt_tokens_details.cache_write_tokens,
// which OpenRouter reports for providers that charge for cache writes.
func reportedCacheWrites(raw string) int64 {
	var body struct {
		Usage struct {
			PromptTokensDetails struct {
				CacheWriteTokens int64 `json:"cache_write_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if raw == "" || json.Unmarshal([]byte(raw), &body) != nil {
		return 0
	}
	return body.Usage.PromptTokensDetails.CacheWriteTokens
}

// inBandError reports an error carried in a 200 response. OpenRouter does
// this when generation fails after the request was accepted: a top-level
// "error", or a choice with finish_reason "error" and its own "error". The
// partial content of such a response must not be treated as the answer.
func inBandError(raw string) error {
	if raw == "" {
		return nil
	}
	type apiError struct {
		Message string `json:"message"`
		Code    any    `json:"code"`
	}
	var body struct {
		Error   *apiError `json:"error"`
		Choices []struct {
			FinishReason string    `json:"finish_reason"`
			Error        *apiError `json:"error"`
		} `json:"choices"`
	}
	if json.Unmarshal([]byte(raw), &body) != nil {
		return nil // the SDK already decoded it; nothing more to learn
	}
	if body.Error != nil {
		return &modelError{body.Error.Code, body.Error.Message}
	}
	if len(body.Choices) > 0 {
		c := body.Choices[0]
		if c.Error != nil {
			return &modelError{c.Error.Code, c.Error.Message}
		}
		if c.FinishReason == "error" {
			return &modelError{nil, `generation failed (finish_reason "error")`}
		}
	}
	return nil
}
