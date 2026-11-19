package handler

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Anthropic Messages API compatibility layer. Inbound /v1/messages requests are
// translated to OpenAI chat completions (which every provider in this router
// speaks) and the responses are translated back, so Claude Code and other
// Anthropic-native clients work without a separate code path per provider.

const anthropicVersion = "2023-06-01"

// anthropicError writes the Anthropic error envelope.
func anthropicError(w http.ResponseWriter, status int, errType, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("anthropic-version", anthropicVersion)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":  "error",
		"error": map[string]string{"type": errType, "message": message},
	})
}

// AnthropicMessages implements POST /v1/messages.
func (h *CompletionHandler) AnthropicMessages(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		anthropicError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
		return
	}
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		anthropicError(w, http.StatusBadRequest, "invalid_request_error", "Invalid JSON request body")
		return
	}
	if maxTokens, ok := req["max_tokens"]; !ok || maxTokens == nil {
		anthropicError(w, http.StatusBadRequest, "invalid_request_error", "max_tokens: field required")
		return
	}

	openAIBody, err := anthropicToOpenAI(req)
	if err != nil {
		anthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	stream, _ := openAIBody["stream"].(bool)

	payload, err := json.Marshal(openAIBody)
	if err != nil {
		anthropicError(w, http.StatusBadRequest, "invalid_request_error", "failed to encode request")
		return
	}

	sub := r.Clone(r.Context())
	sub.URL.Path = "/v1/chat/completions"
	sub.RequestURI = sub.URL.RequestURI()
	sub.Body = io.NopCloser(bytes.NewReader(payload))
	sub.ContentLength = int64(len(payload))
	sub.Header = r.Header.Clone()
	if key := r.Header.Get("x-api-key"); key != "" && sub.Header.Get("Authorization") == "" {
		sub.Header.Set("Authorization", "Bearer "+key)
	}

	model, _ := openAIBody["model"].(string)
	if stream {
		aw := newAnthropicStreamWriter(w, model)
		h.ChatCompletions(aw, sub)
		aw.finish()
		return
	}

	buf := &bufferedWriter{header: http.Header{}, status: http.StatusOK}
	h.ChatCompletions(buf, sub)
	h.writeAnthropicMessage(w, buf.status, buf.buf.Bytes(), model)
}

// writeAnthropicMessage converts a buffered OpenAI completion into an Anthropic message.
func (h *CompletionHandler) writeAnthropicMessage(w http.ResponseWriter, status int, body []byte, model string) {
	if status >= 400 {
		var upstream struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
			} `json:"error"`
		}
		message := strings.TrimSpace(string(body))
		errType := "api_error"
		if json.Unmarshal(body, &upstream) == nil && upstream.Error.Message != "" {
			message = upstream.Error.Message
			if upstream.Error.Type != "" {
				errType = upstream.Error.Type
			}
		}
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			errType = "authentication_error"
		}
		anthropicError(w, status, errType, message)
		return
	}

	var completion map[string]any
	if err := json.Unmarshal(body, &completion); err != nil {
		anthropicError(w, http.StatusBadGateway, "api_error", "upstream returned invalid JSON")
		return
	}
	if msg, ok := completion["message"].(map[string]any); ok {
		completion = msg
	}

	id := anthropicMessageID(completion)
	if completionModel, ok := completion["model"].(string); ok && completionModel != "" {
		model = completionModel
	}

	var content []map[string]any
	finishReason := ""
	if choices, ok := completion["choices"].([]any); ok && len(choices) > 0 {
		if choice, ok := choices[0].(map[string]any); ok {
			msg, _ := choice["message"].(map[string]any)
			if text, ok := msg["reasoning_content"].(string); ok && strings.TrimSpace(text) != "" {
				content = append(content, map[string]any{"type": "thinking", "thinking": text, "signature": ""})
			}
			if text, ok := msg["content"].(string); ok && text != "" {
				content = append(content, map[string]any{"type": "text", "text": text})
			}
			if toolCalls, ok := msg["tool_calls"].([]any); ok {
				for _, raw := range toolCalls {
					tc, _ := raw.(map[string]any)
					fn, _ := tc["function"].(map[string]any)
					name, _ := fn["name"].(string)
					args, _ := fn["arguments"].(string)
					block := map[string]any{
						"type":  "tool_use",
						"id":    stringField(tc, "id"),
						"name":  name,
						"input": parseJSONObject(args),
					}
					content = append(content, block)
				}
			}
			finishReason = stringField(choice, "finish_reason")
		}
	}
	if content == nil {
		content = []map[string]any{}
	}

	response := map[string]any{
		"id":            id,
		"type":          "message",
		"role":          "assistant",
		"model":         model,
		"content":       content,
		"stop_reason":   anthropicStopReason(finishReason, len(content) > 0 && content[len(content)-1]["type"] == "tool_use"),
		"stop_sequence": nil,
		"usage":         anthropicUsage(completion["usage"]),
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("anthropic-version", anthropicVersion)
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(response)
}

// AnthropicCountTokens implements POST /v1/messages/count_tokens with the same
// character/4 estimate 9router uses; upstream providers do not expose a
// tokenizer endpoint we can trust across every backend.
func (h *CompletionHandler) AnthropicCountTokens(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&body); err != nil {
		anthropicError(w, http.StatusBadRequest, "invalid_request_error", "Invalid JSON body")
		return
	}
	chars := countChars(body["system"]) + countChars(body["tools"])
	if messages, ok := body["messages"].([]any); ok {
		for _, raw := range messages {
			msg, _ := raw.(map[string]any)
			chars += countChars(msg["content"])
		}
	}
	tokens := chars / 4
	if chars%4 != 0 {
		tokens++
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("anthropic-version", anthropicVersion)
	_ = json.NewEncoder(w).Encode(map[string]any{"input_tokens": tokens})
}

// countChars mirrors the reference estimator: every string, and every key length.
func countChars(value any) int {
	switch v := value.(type) {
	case nil:
		return 0
	case string:
		return len(v)
	case float64, bool:
		return len(fmt.Sprint(v))
	case []any:
		total := 0
		for _, item := range v {
			total += countChars(item)
		}
		return total
	case map[string]any:
		total := 0
		for key, item := range v {
			total += len(key) + countChars(item)
		}
		return total
	}
	return 0
}

// AnthropicModelGet implements GET /v1/models/{id}. The catalog itself is
// dialect-agnostic (see Models), so this only needs to find the entry.
func (h *CompletionHandler) AnthropicModelGet(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/models/")
	buf := &bufferedWriter{header: http.Header{}, status: http.StatusOK}
	inner := r.Clone(r.Context())
	inner.URL.Path = "/api/_catalog"
	inner.RequestURI = "/api/_catalog"
	h.Models(buf, inner)
	var payload struct {
		Data []ModelItem `json:"data"`
	}
	if err := json.Unmarshal(buf.buf.Bytes(), &payload); err == nil {
		for _, item := range payload.Data {
			if item.ID == id {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(item)
				return
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":  "error",
		"error": map[string]string{"type": "not_found_error", "message": "model: " + id},
	})
}

// anthropicToOpenAI translates a Messages request into a chat completions body.
func anthropicToOpenAI(body map[string]any) (map[string]any, error) {
	out := map[string]any{
		"model":  stringField(body, "model"),
		"stream": boolField(body, "stream"),
	}
	if out["model"] == "" {
		return nil, fmt.Errorf("model: field required")
	}
	if maxTokens, ok := body["max_tokens"].(float64); ok && maxTokens > 0 {
		out["max_tokens"] = int(maxTokens)
	}
	for _, key := range []string{"temperature", "top_p"} {
		if v, ok := body[key]; ok && v != nil {
			out[key] = v
		}
	}
	if stops := toStringSlice(body["stop_sequences"]); len(stops) > 0 {
		out["stop"] = stops
	}

	messages := make([]map[string]any, 0, 8)
	if system := systemText(body["system"]); system != "" {
		messages = append(messages, map[string]any{"role": "system", "content": system})
	}

	if rawMessages, ok := body["messages"].([]any); ok {
		for _, raw := range rawMessages {
			msg, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			messages = append(messages, anthropicMessageToOpenAI(msg)...)
		}
	}
	out["messages"] = messages

	if tools, ok := body["tools"].([]any); ok && len(tools) > 0 {
		converted := make([]map[string]any, 0, len(tools))
		for _, raw := range tools {
			tool, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			schema, ok := tool["input_schema"].(map[string]any)
			if !ok {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			converted = append(converted, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        stringField(tool, "name"),
					"description": stringField(tool, "description"),
					"parameters":  schema,
				},
			})
		}
		out["tools"] = converted
	}
	if choice, ok := body["tool_choice"].(map[string]any); ok {
		switch stringField(choice, "type") {
		case "auto":
			out["tool_choice"] = "auto"
		case "any":
			out["tool_choice"] = "required"
		case "none":
			out["tool_choice"] = "none"
		case "tool":
			out["tool_choice"] = map[string]any{
				"type":     "function",
				"function": map[string]any{"name": stringField(choice, "name")},
			}
		}
	}

	// Extended thinking: budget_tokens → reasoning_effort tier.
	if thinking, ok := body["thinking"].(map[string]any); ok && stringField(thinking, "type") == "enabled" {
		effort := "medium"
		if budget, ok := thinking["budget_tokens"].(float64); ok {
			switch {
			case budget < 4096:
				effort = "low"
			case budget < 16384:
				effort = "medium"
			default:
				effort = "high"
			}
		}
		out["reasoning_effort"] = effort
	}

	return out, nil
}

// anthropicMessageToOpenAI converts one message; tool_result blocks become tool
// messages and tool_use blocks become assistant tool_calls.
func anthropicMessageToOpenAI(msg map[string]any) []map[string]any {
	role := stringField(msg, "role")
	if role != "assistant" {
		role = "user"
	}
	fallback := func(text string) []map[string]any {
		return []map[string]any{{"role": role, "content": text}}
	}

	switch content := msg["content"].(type) {
	case string:
		return []map[string]any{{"role": role, "content": content}}
	case []any:
		var parts []map[string]any
		var toolCalls []map[string]any
		var toolResults []map[string]any

		for _, raw := range content {
			block, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			switch stringField(block, "type") {
			case "text":
				text := stringField(block, "text")
				if text != "" {
					parts = append(parts, map[string]any{"type": "text", "text": text})
				}
			case "image":
				if url := anthropicImageDataURI(block); url != "" {
					parts = append(parts, map[string]any{
						"type":      "image_url",
						"image_url": map[string]any{"url": url},
					})
				}
			case "tool_use":
				input, _ := block["input"].(map[string]any)
				if input == nil {
					input = map[string]any{}
				}
				args, _ := json.Marshal(input)
				toolCalls = append(toolCalls, map[string]any{
					"id":   stringField(block, "id"),
					"type": "function",
					"function": map[string]any{
						"name":      stringField(block, "name"),
						"arguments": string(args),
					},
				})
			case "tool_result":
				toolResults = append(toolResults, map[string]any{
					"role":         "tool",
					"tool_call_id": stringField(block, "tool_use_id"),
					"content":      toolResultText(block["content"]),
				})
			case "thinking":
				// Assistant thinking history has no OpenAI equivalent; the text
				// value is carried as plain content only when nothing else exists.
				if text := stringField(block, "thinking"); text != "" {
					parts = append(parts, map[string]any{"type": "text", "text": text})
				}
			}
		}

		if len(toolResults) > 0 {
			out := toolResults
			if len(parts) > 0 {
				out = append(out, map[string]any{"role": "user", "content": collapseTextParts(parts)})
			}
			return out
		}
		if len(toolCalls) > 0 {
			assistant := map[string]any{"role": "assistant", "tool_calls": toolCalls}
			if len(parts) > 0 {
				assistant["content"] = collapseTextParts(parts)
			}
			return []map[string]any{assistant}
		}
		if len(parts) > 0 {
			return []map[string]any{{"role": role, "content": collapseTextParts(parts)}}
		}
		return fallback("")
	}
	return fallback("")
}

// collapseTextParts keeps a plain string when only text is present (most
// backends reject block arrays for simple prompts).
func collapseTextParts(parts []map[string]any) any {
	textOnly := true
	for _, part := range parts {
		if stringField(part, "type") != "text" {
			textOnly = false
			break
		}
	}
	if textOnly {
		texts := make([]string, 0, len(parts))
		for _, part := range parts {
			texts = append(texts, stringField(part, "text"))
		}
		return strings.Join(texts, "\n")
	}
	return parts
}

func anthropicImageDataURI(block map[string]any) string {
	source, ok := block["source"].(map[string]any)
	if !ok {
		return ""
	}
	if stringField(source, "type") == "url" {
		return stringField(source, "url")
	}
	data := stringField(source, "data")
	if data == "" {
		return ""
	}
	mediaType := stringField(source, "media_type")
	if mediaType == "" {
		mediaType = "image/png"
	}
	return "data:" + mediaType + ";base64," + data
}

func toolResultText(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []any:
		var texts []string
		for _, raw := range v {
			block, ok := raw.(map[string]any)
			if ok && stringField(block, "type") == "text" {
				texts = append(texts, stringField(block, "text"))
			}
		}
		if len(texts) > 0 {
			return strings.Join(texts, "\n")
		}
	}
	if value == nil {
		return ""
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func systemText(value any) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(stripBillingHeader(v))
	case []any:
		var texts []string
		for _, raw := range v {
			block, ok := raw.(map[string]any)
			if ok && stringField(block, "type") == "text" {
				text := strings.TrimSpace(stripBillingHeader(stringField(block, "text")))
				if text != "" {
					texts = append(texts, text)
				}
			}
		}
		return strings.Join(texts, "\n")
	}
	return ""
}

// stripBillingHeader removes the Claude Code billing preamble, which only makes
// sense to Anthropic's own endpoint.
func stripBillingHeader(text string) string {
	if !strings.HasPrefix(text, "x-anthropic-billing-header:") {
		return text
	}
	if newline := strings.Index(text, "\n"); newline >= 0 {
		return text[newline+1:]
	}
	return ""
}

func anthropicUsage(value any) map[string]any {
	usage := map[string]any{"input_tokens": 0, "output_tokens": 0}
	raw, ok := value.(map[string]any)
	if !ok {
		return usage
	}
	prompt := intField(raw, "prompt_tokens")
	completion := intField(raw, "completion_tokens")
	cached, creation := 0, 0
	if details, ok := raw["prompt_tokens_details"].(map[string]any); ok {
		cached = intField(details, "cached_tokens")
		creation = intField(details, "cache_creation_tokens")
	}
	input := prompt - cached - creation
	if input < 0 {
		input = 0
	}
	usage["input_tokens"] = input
	usage["output_tokens"] = completion
	if cached > 0 {
		usage["cache_read_input_tokens"] = cached
	}
	if creation > 0 {
		usage["cache_creation_input_tokens"] = creation
	}
	return usage
}

func anthropicStopReason(finish string, hasToolUse bool) any {
	switch finish {
	case "length":
		return "max_tokens"
	case "tool_calls", "function_call":
		return "tool_use"
	case "", "stop", "null":
		if hasToolUse {
			return "tool_use"
		}
		return "end_turn"
	case "content_filter", "content-filter":
		return "end_turn"
	}
	if hasToolUse {
		return "tool_use"
	}
	return "end_turn"
}

func anthropicMessageID(completion map[string]any) string {
	if id := stringField(completion, "id"); len(id) >= 8 {
		return strings.Replace(id, "chatcmpl-", "msg_", 1)
	}
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "msg_" + hex.EncodeToString(b)
}

func parseJSONObject(raw string) map[string]any {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}
	}
	var out map[string]any
	if json.Unmarshal([]byte(raw), &out) != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func boolField(m map[string]any, key string) bool {
	b, _ := m[key].(bool)
	return b
}

func intField(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

func toStringSlice(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// bufferedWriter captures a handler response so it can be re-encoded.
type bufferedWriter struct {
	header http.Header
	status int
	buf    bytes.Buffer
}

func (b *bufferedWriter) Header() http.Header { return b.header }

func (b *bufferedWriter) WriteHeader(status int) { b.status = status }

func (b *bufferedWriter) Write(p []byte) (int, error) { return b.buf.Write(p) }

// Flush satisfies http.Flusher so streaming handlers do not panic on the
// buffered path; there is nothing to flush until the body is re-encoded.
func (b *bufferedWriter) Flush() {}

// anthropicStreamWriter rewrites the OpenAI SSE stream produced by
// ChatCompletions into Anthropic message events as it is written.
type anthropicStreamWriter struct {
	w       http.ResponseWriter
	flusher http.Flusher
	status  int
	started bool
	closed  bool

	pending  bytes.Buffer
	rawError bytes.Buffer

	model      string
	id         string
	nextIndex  int
	blockType  string
	blockIndex int
	toolBlocks map[int]int
	stopReason string
	usage      map[string]any
}

func newAnthropicStreamWriter(w http.ResponseWriter, model string) *anthropicStreamWriter {
	flusher, _ := w.(http.Flusher)
	return &anthropicStreamWriter{
		w:          w,
		flusher:    flusher,
		status:     http.StatusOK,
		model:      model,
		toolBlocks: map[int]int{},
		usage:      map[string]any{"input_tokens": 0, "output_tokens": 0},
	}
}

func (a *anthropicStreamWriter) Header() http.Header { return a.w.Header() }

func (a *anthropicStreamWriter) WriteHeader(status int) { a.status = status }

func (a *anthropicStreamWriter) Write(p []byte) (int, error) {
	if a.status >= 400 {
		return a.rawError.Write(p)
	}
	a.pending.Write(p)
	for {
		line, err := a.pending.ReadString('\n')
		if err != nil {
			a.pending.WriteString(line)
			break
		}
		a.handleLine(strings.TrimSpace(line))
	}
	return len(p), nil
}

// Flush forwards to the underlying flusher after translating buffered events.
func (a *anthropicStreamWriter) Flush() {
	if a.flusher != nil {
		a.flusher.Flush()
	}
}

// finish closes the stream: error passthrough, message_delta and message_stop.
func (a *anthropicStreamWriter) finish() {
	if a.status >= 400 {
		message := strings.TrimSpace(a.rawError.String())
		errType := "api_error"
		var decoded struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
			} `json:"error"`
		}
		if json.Unmarshal(a.rawError.Bytes(), &decoded) == nil && decoded.Error.Message != "" {
			message = decoded.Error.Message
			if decoded.Error.Type != "" {
				errType = decoded.Error.Type
			}
		}
		if a.status == http.StatusUnauthorized || a.status == http.StatusForbidden {
			errType = "authentication_error"
		}
		anthropicError(a.w, a.status, errType, message)
		return
	}
	if a.closed {
		return
	}
	a.closed = true
	a.ensureStarted()
	a.stopBlock()
	stopReason := any(a.stopReason)
	if stopReason == nil || stopReason == "" {
		stopReason = "end_turn"
	}
	a.emit(map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stopReason, "stop_sequence": nil},
		"usage": a.usage,
	})
	a.emit(map[string]any{"type": "message_stop"})
}

func (a *anthropicStreamWriter) handleLine(line string) {
	if !strings.HasPrefix(line, "data:") {
		return
	}
	payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if payload == "" {
		return
	}
	if payload == "[DONE]" {
		return
	}
	var chunk map[string]any
	if json.Unmarshal([]byte(payload), &chunk) != nil {
		return
	}
	if id := stringField(chunk, "id"); id != "" && a.id == "" {
		a.id = strings.Replace(id, "chatcmpl-", "msg_", 1)
	}
	if model := stringField(chunk, "model"); model != "" {
		a.model = model
	}
	if usage, ok := chunk["usage"].(map[string]any); ok {
		a.usage = anthropicUsage(usage)
	}
	choices, _ := chunk["choices"].([]any)
	if len(choices) == 0 {
		return
	}
	choice, _ := choices[0].(map[string]any)
	delta, _ := choice["delta"].(map[string]any)

	a.ensureStarted()

	if reasoning := stringField(delta, "reasoning_content"); reasoning != "" {
		a.openBlock("thinking")
		a.emitDelta("thinking_delta", "thinking", reasoning)
	}
	if text := stringField(delta, "content"); text != "" {
		a.openBlock("text")
		a.emitDelta("text_delta", "text", text)
	}
	if toolCalls, ok := delta["tool_calls"].([]any); ok {
		for _, raw := range toolCalls {
			tc, _ := raw.(map[string]any)
			index := intField(tc, "index")
			fn, _ := tc["function"].(map[string]any)
			blockIndex, seen := a.toolBlocks[index]
			if !seen {
				a.stopBlock()
				blockIndex = a.nextIndex
				a.nextIndex++
				a.toolBlocks[index] = blockIndex
				a.emit(map[string]any{
					"type":  "content_block_start",
					"index": blockIndex,
					"content_block": map[string]any{
						"type":  "tool_use",
						"id":    stringField(tc, "id"),
						"name":  stringField(fn, "name"),
						"input": map[string]any{},
					},
				})
			}
			if args := stringField(fn, "arguments"); args != "" {
				a.emit(map[string]any{
					"type":  "content_block_delta",
					"index": blockIndex,
					"delta": map[string]any{"type": "input_json_delta", "partial_json": args},
				})
			}
		}
	}
	if finish := stringField(choice, "finish_reason"); finish != "" {
		a.stopReason = anthropicStopReason(finish, false).(string)
	}
}

func (a *anthropicStreamWriter) ensureStarted() {
	if a.started {
		return
	}
	a.started = true
	a.w.Header().Set("Content-Type", "text/event-stream")
	a.w.Header().Set("Cache-Control", "no-cache")
	a.w.Header().Set("Connection", "keep-alive")
	a.w.Header().Set("anthropic-version", anthropicVersion)
	a.w.WriteHeader(http.StatusOK)

	id := a.id
	if id == "" {
		b := make([]byte, 12)
		_, _ = rand.Read(b)
		id = "msg_" + hex.EncodeToString(b)
		a.id = id
	}
	a.emit(map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            id,
			"type":          "message",
			"role":          "assistant",
			"model":         a.model,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage":         map[string]any{"input_tokens": 0, "output_tokens": 0},
		},
	})
}

func (a *anthropicStreamWriter) openBlock(blockType string) {
	if a.blockType == blockType {
		return
	}
	a.stopBlock()
	index := a.nextIndex
	a.nextIndex++
	a.blockType = blockType
	a.blockIndex = index

	block := map[string]any{"type": blockType}
	switch blockType {
	case "text":
		block["text"] = ""
	case "thinking":
		block["thinking"] = ""
	}
	a.emit(map[string]any{"type": "content_block_start", "index": index, "content_block": block})
}

func (a *anthropicStreamWriter) emitDelta(deltaType, field, text string) {
	a.emit(map[string]any{
		"type":  "content_block_delta",
		"index": a.blockIndex,
		"delta": map[string]any{"type": deltaType, field: text},
	})
}

func (a *anthropicStreamWriter) stopBlock() {
	if a.blockType == "" {
		return
	}
	a.emit(map[string]any{"type": "content_block_stop", "index": a.blockIndex})
	a.blockType = ""
}

func (a *anthropicStreamWriter) emit(event map[string]any) {
	encoded, err := json.Marshal(event)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(a.w, "event: %s\ndata: %s\n\n", stringField(event, "type"), encoded)
	if a.flusher != nil {
		a.flusher.Flush()
	}
}
