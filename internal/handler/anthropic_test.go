package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lun-router/internal/customprovider"
)

func anthropicPost(t *testing.T, router http.Handler, path string, body map[string]any, key string) *httptest.ResponseRecorder {
	t.Helper()
	payload, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("x-api-key", key)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// seedGroqProvider registers the mock custom provider and syncs its models, so
// `groq/...` requests route to the test upstream instead of OpenCode.
func seedGroqProvider(t *testing.T, cpStore *customprovider.Store, upstream *httptest.Server) {
	t.Helper()
	p, err := cpStore.Add(customprovider.Provider{
		Name:      "Groq",
		Prefix:    "groq",
		BaseURL:   upstream.URL + "/v1",
		APIKey:    "test-secret",
		IsEnabled: true,
	})
	if err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	if err := cpStore.SetModelIDs(p.ID, []string{"llama-3.3-70b", "deepseek-v3"}); err != nil {
		t.Fatalf("seed models: %v", err)
	}
}

func TestAnthropicMessages_NonStreamText(t *testing.T) {
	cpStore, _, ks, upstream, router := setupTestCustomProviderEnvironment(t)
	seedGroqProvider(t, cpStore, upstream)
	keys := ks.List()

	rec := anthropicPost(t, router, "/v1/messages", map[string]any{
		"model":      "groq/llama-3.3-70b",
		"max_tokens": 256,
		"system":     "be terse",
		"messages": []map[string]any{
			{"role": "user", "content": "hello"},
		},
	}, keys[0].Key)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["type"] != "message" || resp["role"] != "assistant" {
		t.Fatalf("unexpected envelope: %+v", resp)
	}
	if id, _ := resp["id"].(string); !strings.HasPrefix(id, "msg_") {
		t.Errorf("id not msg_ prefixed: %v", resp["id"])
	}
	content, _ := resp["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected one content block, got %+v", content)
	}
	block, _ := content[0].(map[string]any)
	if block["type"] != "text" || !strings.Contains(fmt.Sprint(block["text"]), "Custom provider response") {
		t.Errorf("unexpected text block: %+v", block)
	}
	if resp["stop_reason"] != "end_turn" {
		t.Errorf("stop_reason: %v", resp["stop_reason"])
	}
	usage, _ := resp["usage"].(map[string]any)
	if usage["input_tokens"] == float64(0) || usage["output_tokens"] == float64(0) {
		t.Errorf("usage not mapped: %+v", usage)
	}
}

func TestAnthropicMessages_Stream(t *testing.T) {
	cpStore, _, ks, upstream, router := setupTestCustomProviderEnvironment(t)
	seedGroqProvider(t, cpStore, upstream)
	keys := ks.List()

	rec := anthropicPost(t, router, "/v1/messages", map[string]any{
		"model":      "groq/llama-3.3-70b",
		"max_tokens": 64,
		"stream":     true,
		"messages": []map[string]any{
			{"role": "user", "content": "hello"},
		},
	}, keys[0].Key)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("content-type %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"event: message_start",
		"event: content_block_start",
		"event: content_block_delta",
		"\"type\":\"text_delta\"",
		"event: content_block_stop",
		"event: message_delta",
		"\"stop_reason\":\"end_turn\"",
		"event: message_stop",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("stream missing %q\ngot: %s", want, body)
		}
	}
	if strings.Contains(body, "event: content_block_delta\ndata: {\"choices\"") {
		t.Errorf("OpenAI chunks leaked into stream: %s", body)
	}
}

func TestAnthropicMessages_RequiresMaxTokens(t *testing.T) {
	cpStore, _, ks, upstream, router := setupTestCustomProviderEnvironment(t)
	seedGroqProvider(t, cpStore, upstream)
	keys := ks.List()

	rec := anthropicPost(t, router, "/v1/messages", map[string]any{
		"model":    "groq/llama-3.3-70b",
		"messages": []map[string]any{{"role": "user", "content": "hi"}},
	}, keys[0].Key)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Type != "error" || resp.Error.Type != "invalid_request_error" || !strings.Contains(resp.Error.Message, "max_tokens") {
		t.Errorf("unexpected error envelope: %+v", resp)
	}
}

func TestAnthropicMessages_BadKey(t *testing.T) {
	cpStore, _, _, upstream, router := setupTestCustomProviderEnvironment(t)
	seedGroqProvider(t, cpStore, upstream)

	rec := anthropicPost(t, router, "/v1/messages", map[string]any{
		"model":      "groq/llama-3.3-70b",
		"max_tokens": 16,
		"messages":   []map[string]any{{"role": "user", "content": "hi"}},
	}, "lun-nope")

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Type != "authentication_error" {
		t.Errorf("expected authentication_error, got %+v", resp)
	}
}

func TestAnthropicCountTokens(t *testing.T) {
	_, _, _, _, router := setupTestCustomProviderEnvironment(t)

	rec := anthropicPost(t, router, "/v1/messages/count_tokens", map[string]any{
		"model":    "groq/llama-3.3-70b",
		"system":   "be terse",
		"messages": []map[string]any{{"role": "user", "content": strings.Repeat("a", 400)}},
	}, "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		InputTokens int `json:"input_tokens"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.InputTokens < 100 || resp.InputTokens > 200 {
		t.Errorf("unexpected estimate: %d", resp.InputTokens)
	}
}

func TestAnthropicModelsShape(t *testing.T) {
	cpStore, _, _, upstream, router := setupTestCustomProviderEnvironment(t)
	seedGroqProvider(t, cpStore, upstream)

	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("anthropic-version", "2023-06-01")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Data    []map[string]any `json:"data"`
		HasMore bool             `json:"has_more"`
		FirstID string           `json:"first_id"`
		LastID  string           `json:"last_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("%v: %s", err, rec.Body.String())
	}
	if resp.HasMore || resp.FirstID == "" || resp.LastID == "" {
		t.Errorf("pagination fields missing: %+v", resp)
	}
	if len(resp.Data) == 0 {
		t.Fatalf("no models returned")
	}
	first := resp.Data[0]
	if first["type"] != "model" || first["id"] == "" || first["display_name"] == "" {
		t.Errorf("unexpected model object: %+v", first)
	}
	if _, ok := first["created_at"].(string); !ok {
		t.Errorf("created_at must be RFC3339 string: %+v", first["created_at"])
	}

	// OpenAI clients keep the OpenAI shape on the same route.
	openaiReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	openaiRec := httptest.NewRecorder()
	router.ServeHTTP(openaiRec, openaiReq)
	var openaiResp struct {
		Object string           `json:"object"`
		Data   []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(openaiRec.Body.Bytes(), &openaiResp)
	if openaiResp.Object != "list" {
		t.Errorf("openai shape broken: %s", openaiRec.Body.String()[:200])
	}
}

func TestAnthropicToOpenAITranslation(t *testing.T) {
	body := map[string]any{
		"model":          "groq/llama-3.3-70b",
		"max_tokens":     float64(512),
		"temperature":    0.2,
		"stop_sequences": []any{"END"},
		"system": []any{
			map[string]any{"type": "text", "text": "x-anthropic-billing-header: cc_version=1\nreal system"},
		},
		"thinking": map[string]any{"type": "enabled", "budget_tokens": float64(20000)},
		"tools": []any{
			map[string]any{
				"name":         "Read",
				"description":  "read a file",
				"input_schema": map[string]any{"type": "object", "properties": map[string]any{}},
			},
		},
		"tool_choice": map[string]any{"type": "tool", "name": "Read"},
		"messages": []any{
			map[string]any{"role": "user", "content": "run it"},
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "tool_use", "id": "call_1", "name": "Read", "input": map[string]any{"file_path": "a.txt"}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "call_1", "content": "file body"},
				map[string]any{"type": "text", "text": "thanks"},
			}},
		},
	}

	out, err := anthropicToOpenAI(body)
	if err != nil {
		t.Fatal(err)
	}
	if out["model"] != "groq/llama-3.3-70b" || out["max_tokens"] != 512 || out["temperature"] != 0.2 {
		t.Errorf("scalar mapping wrong: %+v", out)
	}
	if out["reasoning_effort"] != "high" {
		t.Errorf("thinking budget not mapped: %v", out["reasoning_effort"])
	}
	stops, _ := out["stop"].([]string)
	if len(stops) != 1 || stops[0] != "END" {
		t.Errorf("stop_sequences: %v", out["stop"])
	}
	tools, _ := out["tools"].([]map[string]any)
	if len(tools) != 1 {
		t.Fatalf("tools: %+v", out["tools"])
	}
	fn, _ := tools[0]["function"].(map[string]any)
	if tools[0]["type"] != "function" || fn["name"] != "Read" {
		t.Errorf("tool mapping: %+v", tools[0])
	}
	choice, _ := out["tool_choice"].(map[string]any)
	if choice["type"] != "function" {
		t.Errorf("tool_choice mapping: %+v", out["tool_choice"])
	}

	messages, _ := out["messages"].([]map[string]any)
	if len(messages) < 4 {
		t.Fatalf("messages: %+v", messages)
	}
	if messages[0]["role"] != "system" || !strings.Contains(fmt.Sprint(messages[0]["content"]), "real system") {
		t.Errorf("system not folded: %+v", messages[0])
	}
	if strings.Contains(fmt.Sprint(messages[0]["content"]), "billing-header") {
		t.Errorf("billing header not stripped: %+v", messages[0])
	}
	assistant := messages[2]
	if assistant["role"] != "assistant" {
		t.Fatalf("assistant position wrong: %+v", messages)
	}
	toolCalls, _ := assistant["tool_calls"].([]map[string]any)
	if len(toolCalls) != 1 {
		t.Fatalf("tool_calls: %+v", assistant)
	}
	tcFn, _ := toolCalls[0]["function"].(map[string]any)
	if tcFn["name"] != "Read" || !strings.Contains(fmt.Sprint(tcFn["arguments"]), "a.txt") {
		t.Errorf("tool_call mapping: %+v", toolCalls[0])
	}
	if messages[3]["role"] != "tool" || messages[3]["tool_call_id"] != "call_1" {
		t.Errorf("tool_result not mapped to tool role: %+v", messages[3])
	}
}

func TestAnthropicStreamDeltaTranslator(t *testing.T) {
	rec := httptest.NewRecorder()
	aw := newAnthropicStreamWriter(rec, "groq/llama-3.3-70b")

	chunks := []string{
		`{"id":"chatcmpl-abc12345","model":"m","choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
		`{"id":"chatcmpl-abc12345","model":"m","choices":[{"index":0,"delta":{"reasoning_content":"think "}}]}`,
		`{"id":"chatcmpl-abc12345","model":"m","choices":[{"index":0,"delta":{"content":"hi"}}]}`,
		`{"id":"chatcmpl-abc12345","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"Read","arguments":"{\"a\":1}"}}]}}]}`,
		`{"id":"chatcmpl-abc12345","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`,
	}
	for _, chunk := range chunks {
		_, _ = aw.Write([]byte("data: " + chunk + "\n\n"))
	}
	aw.finish()

	body := rec.Body.String()
	for _, want := range []string{
		"event: message_start",
		`"type":"thinking_delta"`,
		`"type":"text_delta"`,
		`"type":"tool_use"`,
		`"type":"input_json_delta"`,
		`"partial_json":"{\"a\":1}"`,
		`"stop_reason":"tool_use"`,
		"event: message_stop",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
	// Text must close before the tool block opens.
	if strings.Index(body, "content_block_stop") > strings.Index(body, `"type":"tool_use"`) {
		t.Errorf("text block not closed before tool_use:\n%s", body)
	}
}

func TestAnthropicAliasesWithoutVPrefix(t *testing.T) {
	cpStore, _, ks, upstream, router := setupTestCustomProviderEnvironment(t)
	seedGroqProvider(t, cpStore, upstream)
	keys := ks.List()

	req := httptest.NewRequest(http.MethodGet, "/models", nil)
	req.Header.Set("x-api-key", keys[0].Key)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /models status %d body %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Data []ModelItem `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Data) == 0 {
		t.Fatalf("GET /models unusable: %v %s", err, rec.Body.String())
	}

	chat := anthropicPost(t, router, "/messages", map[string]any{
		"model":      "groq/llama-3.3-70b",
		"max_tokens": 32,
		"messages":   []map[string]any{{"role": "user", "content": "hi"}},
	}, keys[0].Key)
	if chat.Code != http.StatusOK {
		t.Fatalf("POST /messages status %d body %s", chat.Code, chat.Body.String())
	}

	one := httptest.NewRecorder()
	router.ServeHTTP(one, httptest.NewRequest(http.MethodGet, "/models/groq/llama-3.3-70b", nil))
	if one.Code != http.StatusOK {
		t.Fatalf("GET /models/{id} status %d body %s", one.Code, one.Body.String())
	}
	var item ModelItem
	if err := json.Unmarshal(one.Body.Bytes(), &item); err != nil || item.ID != "groq/llama-3.3-70b" {
		t.Fatalf("unexpected model object: %v %s", err, one.Body.String())
	}
}
