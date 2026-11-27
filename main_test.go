package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"lun-router/internal/antigravity"
	"lun-router/internal/auth"
	"lun-router/internal/caveman"
	"lun-router/internal/compactor"
	"lun-router/internal/handler"
	"lun-router/internal/kilocode"
	"lun-router/internal/model"
	"lun-router/internal/opencode"
	"lun-router/internal/ponytail"
	"lun-router/internal/store"
	"lun-router/internal/usage"
)

func TestAPIKeysWorkflow(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "lun-router-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, err := store.NewKeyStore(tempDir)
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}

	ms, err := store.NewModelStore(tempDir)
	if err != nil {
		t.Fatalf("NewModelStore: %v", err)
	}

	authSvc := newTestAuthService(t)
	server := httptest.NewServer(handler.NewRouter(ks, ms, nil, nil, nil, nil, nil, authSvc, nil))
	loginTestClient(t, server)
	defer server.Close()

	client := server.Client()

	// 1. Initially empty
	resp, err := client.Get(server.URL + "/api/keys")
	if err != nil {
		t.Fatalf("GET /api/keys: %v", err)
	}
	var listResp struct {
		Keys []model.APIKey `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	resp.Body.Close()
	if len(listResp.Keys) != 0 {
		t.Errorf("expected 0 keys, got %d", len(listResp.Keys))
	}

	// 2. Create auto-generated key
	autoPayload, _ := json.Marshal(model.CreateKeyRequest{Name: "Auto Key"})
	resp, err = client.Post(server.URL+"/api/keys", "application/json", bytes.NewReader(autoPayload))
	if err != nil {
		t.Fatalf("POST auto key: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d", resp.StatusCode)
	}
	var autoKey model.APIKey
	if err := json.NewDecoder(resp.Body).Decode(&autoKey); err != nil {
		t.Fatalf("decode auto key: %v", err)
	}
	resp.Body.Close()

	if autoKey.Name != "Auto Key" {
		t.Errorf("expected name 'Auto Key', got '%s'", autoKey.Name)
	}
	if !strings.HasPrefix(autoKey.Key, "sk-") {
		t.Errorf("expected auto key prefix 'sk-', got '%s'", autoKey.Key)
	}
	parts := strings.Split(autoKey.Key, "-")
	if len(parts) != 4 {
		t.Errorf("expected 4 parts in auto key (sk-machineId-keyId-crc), got %d parts (%s)", len(parts), autoKey.Key)
	}

	// 3. Create custom key
	customPayload, _ := json.Marshal(model.CreateKeyRequest{
		Name: "Custom Key",
		Key:  "my-custom-secret-key-12345",
	})
	resp, err = client.Post(server.URL+"/api/keys", "application/json", bytes.NewReader(customPayload))
	if err != nil {
		t.Fatalf("POST custom key: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d", resp.StatusCode)
	}
	var customKey model.APIKey
	if err := json.NewDecoder(resp.Body).Decode(&customKey); err != nil {
		t.Fatalf("decode custom key: %v", err)
	}
	resp.Body.Close()

	if customKey.Key != "my-custom-secret-key-12345" {
		t.Errorf("expected verbatim custom key, got '%s'", customKey.Key)
	}

	// 4. Verify custom key via verify endpoint
	req, _ := http.NewRequest("GET", server.URL+"/api/keys/verify", nil)
	req.Header.Set("Authorization", "Bearer my-custom-secret-key-12345")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("verify custom key: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from verify, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 5. Update key (toggle inactive)
	inactive := false
	newName := "Renamed Auto Key"
	updatePayload, _ := json.Marshal(model.UpdateKeyRequest{
		Name:     &newName,
		IsActive: &inactive,
	})
	putReq, _ := http.NewRequest("PUT", server.URL+"/api/keys/"+autoKey.ID, bytes.NewReader(updatePayload))
	putReq.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(putReq)
	if err != nil {
		t.Fatalf("PUT /api/keys: %v", err)
	}
	var updatedResp struct {
		Key model.APIKey `json:"key"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&updatedResp)
	resp.Body.Close()

	if updatedResp.Key.Name != "Renamed Auto Key" || updatedResp.Key.IsActive != false {
		t.Errorf("update failed: %+v", updatedResp.Key)
	}

	// 6. Verify inactive key is rejected
	req, _ = http.NewRequest("GET", server.URL+"/api/keys/verify", nil)
	req.Header.Set("Authorization", "Bearer "+autoKey.Key)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("verify inactive: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("expected 401 Unauthorized for inactive key, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 7. Delete key
	delReq, _ := http.NewRequest("DELETE", server.URL+"/api/keys/"+customKey.ID, nil)
	resp, err = client.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK on delete, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 8. Confirm count is 1
	resp, _ = client.Get(server.URL + "/api/keys")
	_ = json.NewDecoder(resp.Body).Decode(&listResp)
	resp.Body.Close()
	if len(listResp.Keys) != 1 {
		t.Errorf("expected 1 remaining key, got %d", len(listResp.Keys))
	}
}

// Test OpenCode Free API: Header injection (Issue #4781), Fingerprint tools, and Completions
func TestOpenCodeCompletionsAndHeaders(t *testing.T) {
	sessionRegex := regexp.MustCompile(`^ses_[0-9a-f]{12}[0-9A-Za-z]{14}$`)

	var receivedHeaders http.Header
	var receivedBody map[string]any

	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedHeaders = r.Header.Clone()
		_ = json.NewDecoder(r.Body).Decode(&receivedBody)

		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"id\":\"cmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"big-pickle\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Hello\"}}]}\n\n")
		fmt.Fprintf(w, "data: {\"id\":\"cmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"big-pickle\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\" world!\"}}]}\n\n")
		fmt.Fprintf(w, "data: [DONE]\n\n")
	}))
	defer mockUpstream.Close()

	tempDir, err := os.MkdirTemp("", "lun-opencode-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, err := store.NewKeyStore(tempDir)
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}

	apiKey, err := ks.Create("Test Key", "sk-router-secret-key-1")
	if err != nil {
		t.Fatalf("Create key: %v", err)
	}

	ms, _ := store.NewModelStore(tempDir)
	mockClient := opencode.NewClient(mockUpstream.URL, nil)
	authSvc := newTestAuthService(t)
	routerServer := httptest.NewServer(handler.NewRouter(ks, ms, mockClient, nil, nil, nil, nil, authSvc, nil))
	loginTestClient(t, routerServer)
	defer routerServer.Close()

	client := routerServer.Client()

	// 1. Test Unauthorized request (missing key). Use a jar-less client so the
	// dashboard session installed above does not authenticate this probe.
	unauthReq, _ := http.NewRequest("POST", routerServer.URL+"/v1/chat/completions", bytes.NewReader([]byte(`{}`)))
	unauthReq.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{}).Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth req: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("expected 401 without auth, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 2. Test Non-streaming request with Issue #4781 verification
	compPayload := map[string]any{
		"model": "big-pickle",
		"messages": []map[string]string{
			{"role": "user", "content": "hi"},
		},
		"stream": false,
	}
	payloadBytes, _ := json.Marshal(compPayload)
	req, _ := http.NewRequest("POST", routerServer.URL+"/v1/chat/completions", bytes.NewReader(payloadBytes))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey.Key)

	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("completion request failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200 OK, got %d: %s", resp.StatusCode, string(body))
	}

	var completionResp struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Choices []struct {
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&completionResp); err != nil {
		t.Fatalf("decode completion response: %v", err)
	}
	resp.Body.Close()

	if completionResp.Choices[0].Message.Content != "Hello world!" {
		t.Errorf("expected aggregated 'Hello world!', got '%s'", completionResp.Choices[0].Message.Content)
	}

	// 3. Verify the 5 custom headers required by Issue #4781
	expectedUA := mockClient.VersionManager().GetUserAgent()
	if receivedHeaders.Get("User-Agent") != expectedUA {
		t.Errorf("expected User-Agent '%s', got '%s'", expectedUA, receivedHeaders.Get("User-Agent"))
	}
	if receivedHeaders.Get("x-opencode-client") != opencode.ClientType {
		t.Errorf("expected x-opencode-client '%s', got '%s'", opencode.ClientType, receivedHeaders.Get("x-opencode-client"))
	}
	if receivedHeaders.Get("x-opencode-project") != opencode.Project {
		t.Errorf("expected x-opencode-project '%s', got '%s'", opencode.Project, receivedHeaders.Get("x-opencode-project"))
	}
	sessionVal := receivedHeaders.Get("x-opencode-session")
	if !sessionRegex.MatchString(sessionVal) {
		t.Errorf("expected valid x-opencode-session (ses_<12hex><14base62>), got '%s'", sessionVal)
	}
	if receivedHeaders.Get("x-opencode-session-id") != sessionVal {
		t.Errorf("expected x-opencode-session-id to match session, got '%s'", receivedHeaders.Get("x-opencode-session-id"))
	}
	if receivedHeaders.Get("x-session-affinity") != sessionVal {
		t.Errorf("expected x-session-affinity to match session, got '%s'", receivedHeaders.Get("x-session-affinity"))
	}
	if receivedHeaders.Get("Authorization") != "Bearer public" {
		t.Errorf("expected Authorization 'Bearer public', got '%s'", receivedHeaders.Get("Authorization"))
	}

	// 4. Verify Fingerprint tools injected into body (v2 required: read, shell)
	tools, ok := receivedBody["tools"].([]any)
	if !ok || len(tools) < 2 {
		t.Errorf("expected at least 2 fingerprint tools in body, got: %+v", receivedBody["tools"])
	} else {
		toolNames := make(map[string]bool)
		for _, tool := range tools {
			if tMap, ok := tool.(map[string]any); ok {
				if fn, ok := tMap["function"].(map[string]any); ok {
					if name, ok := fn["name"].(string); ok {
						toolNames[name] = true
					}
				}
			}
		}
		for _, required := range []string{"read", "shell"} {
			if !toolNames[required] {
				t.Errorf("missing fingerprint tool: %s", required)
			}
		}
	}

	// 5. Test Streaming response
	compPayload["stream"] = true
	streamBytes, _ := json.Marshal(compPayload)
	streamReq, _ := http.NewRequest("POST", routerServer.URL+"/v1/chat/completions", bytes.NewReader(streamBytes))
	streamReq.Header.Set("Content-Type", "application/json")
	streamReq.Header.Set("Authorization", "Bearer "+apiKey.Key)

	streamResp, err := client.Do(streamReq)
	if err != nil {
		t.Fatalf("stream req: %v", err)
	}
	if streamResp.Header.Get("Content-Type") != "text/event-stream" {
		t.Errorf("expected text/event-stream, got '%s'", streamResp.Header.Get("Content-Type"))
	}
	streamBody, _ := io.ReadAll(streamResp.Body)
	streamResp.Body.Close()
	if !strings.Contains(string(streamBody), "Hello") {
		t.Errorf("expected stream body to contain 'Hello', got '%s'", string(streamBody))
	}
}

// Test live completion with real OpenCode Free upstream
func TestOpenCodeLiveCompletion(t *testing.T) {
	if os.Getenv("CI") != "" {
		t.Skip("skipping live test in CI")
	}

	tempDir, err := os.MkdirTemp("", "lun-live-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, _ := store.NewKeyStore(tempDir)
	key, _ := ks.Create("Live Test Key", "sk-live-key")

	ms, _ := store.NewModelStore(tempDir)
	authSvc := newTestAuthService(t)
	server := httptest.NewServer(handler.NewRouter(ks, ms, nil, nil, nil, nil, nil, authSvc, nil))
	loginTestClient(t, server)
	defer server.Close()

	payload := map[string]any{
		"model": "big-pickle",
		"messages": []map[string]string{
			{"role": "user", "content": "respond with the single word: PONG"},
		},
		"stream": false,
	}
	data, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", server.URL+"/v1/chat/completions", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key.Key)

	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("live request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
			t.Skipf("Live OpenCode returned %d (rate-limit / temporary upstream gate): %s", resp.StatusCode, string(b))
			return
		}
		t.Fatalf("expected 200 OK from live OpenCode, got %d: %s", resp.StatusCode, string(b))
	}

	var res struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		t.Fatalf("decode: %v", err)
	}

	t.Logf("Live OpenCode Response: %q", res.Choices[0].Message.Content)
	if len(res.Choices[0].Message.Content) == 0 {
		t.Errorf("expected non-empty completion response")
	}
}

// Test /v1/models endpoint
func TestOpenCodeModelsEndpoint(t *testing.T) {
	compH := handler.NewCompletionHandler(nil, nil, nil, nil, nil, nil, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", compH.Models)
	server := httptest.NewServer(mux)
	defer server.Close()

	resp, err := server.Client().Get(server.URL + "/v1/models")
	if err != nil {
		t.Fatalf("GET /v1/models: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}
	var data struct {
		Data []handler.ModelItem `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		t.Fatalf("decode models: %v", err)
	}
	resp.Body.Close()

	if len(data.Data) == 0 {
		t.Errorf("expected non-empty models list")
	}

	foundReasoning := false
	for _, m := range data.Data {
		if m.Capabilities != nil && m.Capabilities.Reasoning {
			foundReasoning = true
			if len(m.ThinkingLevels) == 0 {
				t.Errorf("expected model %s with reasoning to have thinking_levels", m.ID)
			}
			break
		}
	}
	if !foundReasoning {
		t.Errorf("expected at least one reasoning model in /v1/models")
	}
}

// Test Provider Models enable/disable toggle & completion rejection
func TestOpenCodeModelEnableDisable(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "lun-models-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	key, _ := ks.Create("Admin Key", "sk-test-admin-key")

	authSvc := newTestAuthService(t)
	server := httptest.NewServer(handler.NewRouter(ks, ms, nil, nil, nil, nil, nil, authSvc, nil))
	loginTestClient(t, server)
	defer server.Close()

	client := server.Client()

	// 1. Initial list from /api/providers/opencode/models
	resp, err := client.Get(server.URL + "/api/providers/opencode/models")
	if err != nil {
		t.Fatalf("GET provider models: %v", err)
	}
	var provResp struct {
		Provider string              `json:"provider"`
		Models   []handler.ModelItem `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&provResp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	resp.Body.Close()

	if len(provResp.Models) == 0 {
		t.Fatalf("expected non-empty models list")
	}

	targetModel := "opencode/big-pickle"
	var found bool
	for _, m := range provResp.Models {
		if m.ID == targetModel {
			found = true
			if !m.Enabled {
				t.Errorf("expected model %s to be enabled initially", targetModel)
			}
			break
		}
	}
	if !found {
		t.Fatalf("model %s not found in provider models", targetModel)
	}

	// 2. Disable targetModel
	disablePayload, _ := json.Marshal(map[string]any{
		"model":   targetModel,
		"enabled": false,
	})
	putReq, _ := http.NewRequest("PUT", server.URL+"/api/providers/opencode/models", bytes.NewReader(disablePayload))
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := client.Do(putReq)
	if err != nil {
		t.Fatalf("PUT disable model: %v", err)
	}
	if putResp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK, got %d", putResp.StatusCode)
	}
	putResp.Body.Close()

	// 3. Confirm targetModel is disabled in /api/providers/opencode/models
	var provResp2 struct {
		Provider string              `json:"provider"`
		Models   []handler.ModelItem `json:"models"`
	}
	resp, _ = client.Get(server.URL + "/api/providers/opencode/models")
	_ = json.NewDecoder(resp.Body).Decode(&provResp2)
	resp.Body.Close()
	var targetModelDisabled bool
	for _, m := range provResp2.Models {
		if m.ID == targetModel {
			if m.Enabled {
				t.Errorf("expected model %s to be disabled now", targetModel)
			} else {
				targetModelDisabled = true
			}
		}
	}
	if !targetModelDisabled {
		t.Errorf("model %s was not found or not marked disabled in provResp2", targetModel)
	}

	// 4. Confirm targetModel is excluded from /v1/models
	v1Resp, _ := client.Get(server.URL + "/v1/models")
	var v1Data struct {
		Data []handler.ModelItem `json:"data"`
	}
	_ = json.NewDecoder(v1Resp.Body).Decode(&v1Data)
	v1Resp.Body.Close()
	for _, m := range v1Data.Data {
		if m.ID == targetModel {
			t.Errorf("model %s should NOT appear in /v1/models when disabled", targetModel)
		}
	}

	// 5. Confirm /v1/chat/completions rejects disabled model with 400
	chatPayload, _ := json.Marshal(map[string]any{
		"model":    targetModel,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	chatReq, _ := http.NewRequest("POST", server.URL+"/v1/chat/completions", bytes.NewReader(chatPayload))
	chatReq.Header.Set("Content-Type", "application/json")
	chatReq.Header.Set("Authorization", "Bearer "+key.Key)
	chatResp, err := client.Do(chatReq)
	if err != nil {
		t.Fatalf("chat request: %v", err)
	}
	if chatResp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 Bad Request for disabled model, got %d", chatResp.StatusCode)
	}
	chatResp.Body.Close()

	// 6. Re-enable targetModel
	enablePayload, _ := json.Marshal(map[string]any{
		"model":   targetModel,
		"enabled": true,
	})
	putReq2, _ := http.NewRequest("PUT", server.URL+"/api/providers/opencode/models", bytes.NewReader(enablePayload))
	putReq2.Header.Set("Content-Type", "application/json")
	putResp2, _ := client.Do(putReq2)
	putResp2.Body.Close()

	// 7. Confirm targetModel is back in /v1/models
	v1Resp2, _ := client.Get(server.URL + "/v1/models")
	_ = json.NewDecoder(v1Resp2.Body).Decode(&v1Data)
	v1Resp2.Body.Close()
	var reEnabledFound bool
	for _, m := range v1Data.Data {
		if m.ID == targetModel {
			reEnabledFound = true
			break
		}
	}
	if !reEnabledFound {
		t.Errorf("expected %s to reappear in /v1/models after re-enabling", targetModel)
	}
}

// Test OpenCode rate limits are surfaced without rotating the session.
func TestOpenCodeRateLimitDoesNotRotateSession(t *testing.T) {
	var requestCount int
	var sessionsSeen []string

	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		sessionsSeen = append(sessionsSeen, r.Header.Get("x-opencode-session"))

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"FreeUsageLimitError","message":"Session limit reached"}}`))
	}))
	defer mockUpstream.Close()

	tempDir, err := os.MkdirTemp("", "lun-ratelimit-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	key, _ := ks.Create("Rate Limit Test Key", "sk-ratelimit-key-1")

	client := opencode.NewClient(mockUpstream.URL, nil)
	authSvc := newTestAuthService(t)
	router := handler.NewRouter(ks, ms, client, nil, nil, nil, nil, authSvc, nil)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	send := func() int {
		payload := map[string]any{
			"model": "big-pickle",
			"messages": []map[string]string{
				{"role": "user", "content": "hello"},
			},
			"stream": false,
		}
		payloadBytes, _ := json.Marshal(payload)
		req, _ := http.NewRequest("POST", server.URL+"/v1/chat/completions", bytes.NewReader(payloadBytes))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key.Key)

		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	if status := send(); status != http.StatusTooManyRequests {
		t.Fatalf("expected 429 to be surfaced, got %d", status)
	}
	if status := send(); status != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on second call, got %d", status)
	}

	if requestCount != 2 {
		t.Errorf("expected one upstream request per call (no retry), got %d", requestCount)
	}
	if len(sessionsSeen) != 2 {
		t.Fatalf("expected 2 sessions recorded, got %d", len(sessionsSeen))
	}
	if sessionsSeen[0] != sessionsSeen[1] {
		t.Errorf("session should stay stable, got %q then %q", sessionsSeen[0], sessionsSeen[1])
	}

	currentStored := client.SessionManager().Get(key.Key)
	if currentStored != sessionsSeen[0] {
		t.Errorf("expected session manager to keep %s, got %s", sessionsSeen[0], currentStored)
	}
}

// Test /api/models/test: Ping model with empty prompt
func TestOpenCodeModelTestPing(t *testing.T) {
	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)

		// Verify probe prompt was sent
		messages, _ := body["messages"].([]any)
		if len(messages) > 0 {
			if first, ok := messages[0].(map[string]any); ok {
				if first["content"] != "ping" && first["content"] != "" {
					t.Errorf("expected probe prompt content 'ping' or '', got: %v", first["content"])
				}
			}
		}

		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"id\":\"cmpl-ping\",\"choices\":[{\"delta\":{\"content\":\"OK\"}}]}\n\n")
		fmt.Fprintf(w, "data: [DONE]\n\n")
	}))
	defer mockUpstream.Close()

	tempDir, _ := os.MkdirTemp("", "lun-ping-test-*")
	defer os.RemoveAll(tempDir)

	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	client := opencode.NewClient(mockUpstream.URL, nil)

	authSvc := newTestAuthService(t)
	router := handler.NewRouter(ks, ms, client, nil, nil, nil, nil, authSvc, nil)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	// 1. Ping enabled model
	pingPayload, _ := json.Marshal(map[string]string{
		"model": "big-pickle",
	})
	resp, err := server.Client().Post(server.URL+"/api/models/test", "application/json", bytes.NewReader(pingPayload))
	if err != nil {
		t.Fatalf("POST /api/models/test: %v", err)
	}
	var result struct {
		OK        bool   `json:"ok"`
		Model     string `json:"model"`
		LatencyMs int64  `json:"latency_ms"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&result)
	resp.Body.Close()

	if !result.OK || result.Model != "big-pickle" {
		t.Errorf("expected ok: true for big-pickle, got %+v", result)
	}

	// 2. Disable model and verify ping returns ok: false
	_ = ms.SetDisabled("opencode", "big-pickle", true)

	resp, _ = server.Client().Post(server.URL+"/api/models/test", "application/json", bytes.NewReader(pingPayload))
	var disabledResult struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&disabledResult)
	resp.Body.Close()

	if disabledResult.OK {
		t.Errorf("expected ok: false for disabled model, got true")
	}

	// 3. Test batch ping of multiple models concurrently
	_ = ms.SetDisabled("opencode", "big-pickle", false)
	batchPayload, _ := json.Marshal(map[string]any{
		"models":      []string{"big-pickle", "ling-3.1-flash-free"},
		"concurrency": 2,
	})
	resp, err = server.Client().Post(server.URL+"/api/models/test", "application/json", bytes.NewReader(batchPayload))
	if err != nil {
		t.Fatalf("POST /api/models/test batch: %v", err)
	}
	var batchResult struct {
		OK      bool                      `json:"ok"`
		Total   int                       `json:"total"`
		Passed  int                       `json:"passed"`
		Results []handler.ModelTestResult `json:"results"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&batchResult)
	resp.Body.Close()

	if !batchResult.OK || batchResult.Total != 2 || batchResult.Passed != 2 {
		t.Errorf("expected 2 passed models in batch, got %+v", batchResult)
	}
}

// Test OpenCode Version Manager & Cache
func TestOpenCodeVersionManager(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "lun-version-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	vm := opencode.NewVersionManager(tempDir, 1*time.Hour)
	if vm.GetVersion() != opencode.DefaultVersion {
		t.Errorf("expected default version %s, got %s", opencode.DefaultVersion, vm.GetVersion())
	}
	expectedUA := fmt.Sprintf("opencode/latest/%s/cli", opencode.DefaultVersion)
	if vm.GetUserAgent() != expectedUA {
		t.Errorf("expected UA %s, got %s", expectedUA, vm.GetUserAgent())
	}

	// Test updating version
	vm.SetVersion("2.0.29")
	if vm.GetVersion() != "2.0.29" {
		t.Errorf("expected updated version 2.0.29, got %s", vm.GetVersion())
	}
	expectedUA2 := "opencode/latest/2.0.29/cli"
	if vm.GetUserAgent() != expectedUA2 {
		t.Errorf("expected UA %s, got %s", expectedUA2, vm.GetUserAgent())
	}

	// Verify persistence: second manager loads cached version from file
	vm2 := opencode.NewVersionManager(tempDir, 1*time.Hour)
	if vm2.GetVersion() != "2.0.29" {
		t.Errorf("expected loaded cached version 2.0.29, got %s", vm2.GetVersion())
	}

	// Test /api/providers/opencode/models returns the version
	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	client := opencode.NewClient("", vm2)
	authSvc := newTestAuthService(t)
	router := handler.NewRouter(ks, ms, client, nil, nil, nil, nil, authSvc, nil)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	resp, err := server.Client().Get(server.URL + "/api/providers/opencode/models")
	if err != nil {
		t.Fatalf("GET /api/providers/opencode/models: %v", err)
	}
	var provData struct {
		Provider string `json:"provider"`
		Version  string `json:"version"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&provData)
	resp.Body.Close()

	if provData.Version != "2.0.29" {
		t.Errorf("expected provider models version 2.0.29, got %s", provData.Version)
	}
}

func TestSPAStaticServing(t *testing.T) {
	mockFS := fstest.MapFS{
		"index.html": &fstest.MapFile{
			Data: []byte("<!DOCTYPE html><html><body><h1>Lun Router</h1></body></html>"),
		},
		"robots.txt": &fstest.MapFile{
			Data: []byte("User-agent: *\nDisallow:"),
		},
	}

	authSvc := newTestAuthService(t)
	router := handler.NewRouter(nil, nil, nil, nil, nil, nil, nil, authSvc, nil, mockFS)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	client := server.Client()

	// 1. Root /
	resp, err := client.Get(server.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK for /, got %d", resp.StatusCode)
	}
	if !strings.Contains(string(body), "Lun Router") {
		t.Errorf("expected HTML body, got %s", string(body))
	}

	// 2. Static asset /robots.txt
	resp, err = client.Get(server.URL + "/robots.txt")
	if err != nil {
		t.Fatalf("GET /robots.txt: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK for /robots.txt, got %d", resp.StatusCode)
	}
	if !strings.Contains(string(body), "User-agent") {
		t.Errorf("expected robots.txt body, got %s", string(body))
	}

	// 3. SPA Route fallback /opencode -> index.html
	resp, err = client.Get(server.URL + "/opencode")
	if err != nil {
		t.Fatalf("GET /opencode: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK for /opencode fallback, got %d", resp.StatusCode)
	}
	if !strings.Contains(string(body), "Lun Router") {
		t.Errorf("expected fallback to index.html, got %s", string(body))
	}

	// 4. API 404 does NOT fall back to index.html
	resp, err = client.Get(server.URL + "/api/unknown-endpoint")
	if err != nil {
		t.Fatalf("GET /api/unknown-endpoint: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 for unknown API path, got %d", resp.StatusCode)
	}

	// 5. POST on static route returns 405
	resp, err = client.Post(server.URL+"/some-page", "text/plain", nil)
	if err != nil {
		t.Fatalf("POST /some-page: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("expected 405 for POST to static route, got %d", resp.StatusCode)
	}
}

func TestResponsesAssistantOutputText(t *testing.T) {
	var receivedBody map[string]any

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/inference/v1/responses" {
			_ = json.NewDecoder(r.Body).Decode(&receivedBody)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"Hello back\"}\n\n")
			fmt.Fprintf(w, "data: [DONE]\n\n")
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	client := opencode.NewClient(upstream.URL, nil)

	ctx := context.Background()
	bodyMap := map[string]any{
		"model": "muse-spark-1.2-contributor-free",
		"messages": []map[string]any{
			{"role": "user", "content": "Hello"},
			{"role": "assistant", "content": "Hi there!"},
			{"role": "user", "content": "How are you?"},
		},
	}

	resp, err := client.ExecuteChat(ctx, bodyMap, "test", "")
	if err != nil {
		t.Fatalf("ExecuteChat: %v", err)
	}
	resp.Body.Close()

	inputList, ok := receivedBody["input"].([]any)
	if !ok || len(inputList) != 3 {
		t.Fatalf("expected 3 input items in Responses API body, got %v", receivedBody["input"])
	}

	// Verify user message has type: input_text
	userMsg1 := inputList[0].(map[string]any)
	userContent1 := userMsg1["content"].([]any)[0].(map[string]any)
	if userContent1["type"] != "input_text" {
		t.Errorf("expected input_text for user, got %v", userContent1["type"])
	}

	// Verify assistant message has type: output_text (NOT input_text!)
	asstMsg := inputList[1].(map[string]any)
	asstContent := asstMsg["content"].([]any)[0].(map[string]any)
	if asstContent["type"] != "output_text" {
		t.Errorf("expected output_text for assistant, got %v", asstContent["type"])
	}

	// Verify second user message has type: input_text
	userMsg2 := inputList[2].(map[string]any)
	userContent2 := userMsg2["content"].([]any)[0].(map[string]any)
	if userContent2["type"] != "input_text" {
		t.Errorf("expected input_text for second user msg, got %v", userContent2["type"])
	}
}

func TestResponsesStreamTranslation(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\"}\n\n")
		fmt.Fprintf(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Hi there! I'm\"}\n\n")
		fmt.Fprintf(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\" Muse Spark\"}\n\n")
		fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n")
	}))
	defer upstream.Close()

	client := opencode.NewClient(upstream.URL, nil)
	authSvc := newTestAuthService(t)
	router := handler.NewRouter(nil, nil, client, nil, nil, nil, nil, authSvc, nil)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	reqBody := `{"model":"muse-spark-1.3-contributor-free","messages":[{"role":"user","content":"hi"}],"stream":true}`
	req, _ := http.NewRequest("POST", server.URL+"/api/chat/completions", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /api/chat/completions: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	var chunks []string
	var fullText strings.Builder

	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			data := strings.TrimPrefix(line, "data: ")
			if data == "[DONE]" {
				chunks = append(chunks, "[DONE]")
				break
			}
			var obj struct {
				Object  string `json:"object"`
				Choices []struct {
					Delta struct {
						Content string `json:"content"`
					} `json:"delta"`
					FinishReason string `json:"finish_reason"`
				} `json:"choices"`
			}
			if err := json.Unmarshal([]byte(data), &obj); err == nil {
				if obj.Object == "chat.completion.chunk" && len(obj.Choices) > 0 {
					fullText.WriteString(obj.Choices[0].Delta.Content)
					chunks = append(chunks, obj.Choices[0].Delta.Content)
				}
			}
		}
	}

	if fullText.String() != "Hi there! I'm Muse Spark" {
		t.Errorf("expected translated text \"Hi there! I'm Muse Spark\", got %q", fullText.String())
	}
	if len(chunks) == 0 || chunks[len(chunks)-1] != "[DONE]" {
		t.Errorf("expected [DONE] at the end, chunks=%v", chunks)
	}
}

func TestAntigravityAccountsAndProvider(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "lun-antigravity-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	agStore, _ := antigravity.NewAccountStore(tempDir)
	agClient := antigravity.NewClient(agStore)

	authSvc := newTestAuthService(t)
	router := handler.NewRouter(ks, ms, nil, agClient, nil, nil, nil, authSvc, nil)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	client := server.Client()

	// 1. Initial accounts should be empty
	resp, err := client.Get(server.URL + "/api/providers/antigravity/accounts")
	if err != nil {
		t.Fatalf("GET accounts: %v", err)
	}
	var listResp struct {
		Accounts []antigravity.Account `json:"accounts"`
		Count    int                   `json:"count"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&listResp)
	resp.Body.Close()
	if listResp.Count != 0 {
		t.Errorf("expected 0 accounts initially, got %d", listResp.Count)
	}

	// 2. Add an account manually (token/credential paste)
	addPayload, _ := json.Marshal(map[string]string{
		"email":        "test-user@gmail.com",
		"projectId":    "cloudaicompanion-test-123",
		"accessToken":  "ya29.fake-access-token",
		"refreshToken": "1//fake-refresh-token",
	})
	resp, err = client.Post(server.URL+"/api/providers/antigravity/accounts", "application/json", bytes.NewReader(addPayload))
	if err != nil {
		t.Fatalf("POST account: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d", resp.StatusCode)
	}
	var createdAcc antigravity.Account
	_ = json.NewDecoder(resp.Body).Decode(&createdAcc)
	resp.Body.Close()

	if createdAcc.Email != "test-user@gmail.com" {
		t.Errorf("expected email 'test-user@gmail.com', got '%s'", createdAcc.Email)
	}
	if createdAcc.ProjectID != "cloudaicompanion-test-123" {
		t.Errorf("expected projectId 'cloudaicompanion-test-123', got '%s'", createdAcc.ProjectID)
	}
	if !createdAcc.IsActive {
		t.Errorf("expected newly created account to be active")
	}

	// 3. List accounts and verify masking
	resp, _ = client.Get(server.URL + "/api/providers/antigravity/accounts")
	_ = json.NewDecoder(resp.Body).Decode(&listResp)
	resp.Body.Close()
	if listResp.Count != 1 {
		t.Errorf("expected 1 account in list, got %d", listResp.Count)
	}

	// 4. Toggle account active state
	togglePayload, _ := json.Marshal(map[string]bool{"isActive": false})
	req, _ := http.NewRequest("PUT", server.URL+"/api/providers/antigravity/accounts/"+createdAcc.ID, bytes.NewReader(togglePayload))
	req.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("toggle account: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK for toggle, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	acc, ok := agStore.Get(createdAcc.ID)
	if !ok || acc.IsActive {
		t.Errorf("expected account to be inactive in store")
	}

	// 5. Test OAuth Auth URL generation
	resp, err = client.Get(server.URL + "/api/providers/antigravity/oauth/auth-url")
	if err != nil {
		t.Fatalf("GET auth-url: %v", err)
	}
	var oauthResp struct {
		AuthURL  string `json:"authUrl"`
		ClientID string `json:"clientId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&oauthResp)
	resp.Body.Close()
	if !strings.Contains(oauthResp.AuthURL, "accounts.google.com") || oauthResp.ClientID != antigravity.ClientID() {
		t.Errorf("unexpected oauth authUrl: %+v", oauthResp)
	}

	// 6. Test Antigravity Models list
	resp, err = client.Get(server.URL + "/api/providers/antigravity/models")
	if err != nil {
		t.Fatalf("GET models: %v", err)
	}
	var modelsResp struct {
		Provider string              `json:"provider"`
		Models   []handler.ModelItem `json:"models"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&modelsResp)
	resp.Body.Close()
	if modelsResp.Provider != "antigravity" || len(modelsResp.Models) == 0 {
		t.Errorf("unexpected models response: %+v", modelsResp)
	}

	// 7. Toggle Antigravity model enabled state
	modelTogglePayload, _ := json.Marshal(map[string]any{
		"model":   "gemini-3.8-flash",
		"enabled": false,
	})
	req, _ = http.NewRequest("PUT", server.URL+"/api/providers/antigravity/models", bytes.NewReader(modelTogglePayload))
	req.Header.Set("Content-Type", "application/json")
	resp, _ = client.Do(req)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 for model disable, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	if !ms.IsDisabled("antigravity", "gemini-3.8-flash") {
		t.Errorf("expected gemini-3.8-flash to be disabled in modelStore")
	}

	// 8. Delete account
	req, _ = http.NewRequest("DELETE", server.URL+"/api/providers/antigravity/accounts/"+createdAcc.ID, nil)
	resp, _ = client.Do(req)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 for delete, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	if _, ok := agStore.Get(createdAcc.ID); ok {
		t.Errorf("expected account to be deleted from store")
	}
}

func TestAntigravityQuotaTracker(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "lun-router-quota-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	agStore, _ := antigravity.NewAccountStore(tempDir)
	agClient := antigravity.NewClient(agStore)

	authSvc := newTestAuthService(t)
	router := handler.NewRouter(ks, ms, nil, agClient, nil, nil, nil, authSvc, nil)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	client := server.Client()

	// Seed two accounts: acc1 and acc2
	acc1 := &antigravity.Account{
		ID:        "acc_1",
		Email:     "acc1@gmail.com",
		IsActive:  true,
		CreatedAt: time.Now(),
	}
	acc2 := &antigravity.Account{
		ID:        "acc_2",
		Email:     "acc2@gmail.com",
		IsActive:  true,
		CreatedAt: time.Now(),
	}
	_ = agStore.Save(acc1)
	_ = agStore.Save(acc2)

	// Check IsExhausted initially false
	if agClient.IsExhausted(acc1.ID, "gemini-3.8-flash") {
		t.Errorf("expected acc1 to not be exhausted initially")
	}

	// Mark acc1 exhausted for gemini
	agClient.MarkExhausted(acc1.ID, "gemini-3.8-flash", time.Now().Add(10*time.Minute))
	if !agClient.IsExhausted(acc1.ID, "gemini-3.8-flash") {
		t.Errorf("expected acc1 to be marked exhausted")
	}

	// GetActiveForModel should pick acc2 since acc1 is exhausted for gemini
	chosen, ok := agClient.GetActiveForModel("gemini-3.8-flash")
	if !ok || chosen.ID != acc2.ID {
		t.Errorf("expected GetActiveForModel to select unexhausted acc2, got: %+v", chosen)
	}

	// Test GET /api/providers/antigravity/quota
	req, _ := http.NewRequest("GET", server.URL+"/api/providers/antigravity/quota", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("failed to get quotas: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 for /api/providers/antigravity/quota, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Test GET /api/providers/antigravity/accounts/nonexistent/quota returns 404
	req, _ = http.NewRequest("GET", server.URL+"/api/providers/antigravity/accounts/nonexistent/quota", nil)
	resp, _ = client.Do(req)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 for nonexistent account quota, got %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestCompactorWorkflow(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "lun-compactor-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	compactorSvc, err := compactor.NewService(tempDir)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	authSvc := newTestAuthService(t)
	router := handler.NewRouter(ks, ms, nil, nil, compactorSvc, nil, nil, authSvc, nil)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	client := server.Client()

	// 1. GET /api/compactor status (canonical route)
	resp, err := client.Get(server.URL + "/api/compactor")
	if err != nil {
		t.Fatalf("GET /api/compactor: %v", err)
	}
	var statusResp struct {
		Enabled bool           `json:"enabled"`
		Stats   map[string]any `json:"stats"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&statusResp); err != nil {
		t.Fatalf("decode compactor status: %v", err)
	}
	resp.Body.Close()

	if !statusResp.Enabled {
		t.Errorf("expected enabled to be true initially")
	}
	// 2. POST /api/compactor/test simulation
	longDiff := strings.Join([]string{
		"diff --git a/app.js b/app.js",
		"index 123..456 100644",
		"--- a/app.js",
		"+++ b/app.js",
		"@@ -1,3 +1,150 @@",
	}, "\n")
	for i := 0; i < 150; i++ {
		longDiff += fmt.Sprintf("\n+line %d %s", i, strings.Repeat("a", 25))
	}

	testPayload, _ := json.Marshal(map[string]string{"text": longDiff})
	resp, err = client.Post(server.URL+"/api/compactor/test", "application/json", bytes.NewReader(testPayload))
	if err != nil {
		t.Fatalf("POST /api/compactor/test: %v", err)
	}
	var testResp struct {
		Filter       string  `json:"filter"`
		OriginalSize int     `json:"original_size"`
		SavedBytes   int     `json:"saved_bytes"`
		SavedPercent float64 `json:"saved_percent"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&testResp); err != nil {
		t.Fatalf("decode test response: %v", err)
	}
	resp.Body.Close()

	if testResp.Filter != "git-diff" {
		t.Errorf("expected filter git-diff, got %s", testResp.Filter)
	}
	if testResp.SavedBytes <= 0 {
		t.Errorf("expected saved_bytes > 0, got %d", testResp.SavedBytes)
	}

	// 3. PUT /api/compactor toggle off with the canonical key
	togglePayload, _ := json.Marshal(map[string]any{"enabled": false})
	req, _ := http.NewRequest("PUT", server.URL+"/api/compactor", bytes.NewReader(togglePayload))
	req.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("PUT /api/compactor: %v", err)
	}
	var updateResp struct {
		Enabled bool `json:"enabled"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&updateResp)
	resp.Body.Close()

	if updateResp.Enabled {
		t.Errorf("expected enabled to be false after toggle")
	}
	// 4. Toggle back on
	togglePayload, _ = json.Marshal(map[string]any{"enabled": true})
	req, _ = http.NewRequest("PUT", server.URL+"/api/compactor", bytes.NewReader(togglePayload))
	req.Header.Set("Content-Type", "application/json")
	resp, _ = client.Do(req)
	_ = json.NewDecoder(resp.Body).Decode(&updateResp)
	resp.Body.Close()

	if !updateResp.Enabled {
		t.Errorf("expected enabled to be true after second toggle")
	}
}

func TestUsageEndpoint(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "lun-usage-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	usageSvc, err := usage.NewService(tempDir)
	if err != nil {
		t.Fatalf("usage.NewService: %v", err)
	}
	defer usageSvc.Close()

	usageSvc.Record(usage.Event{KeyID: "k1", KeyName: "laptop", Provider: "opencode", Model: "big-pickle", Status: 200, In: 100, Out: 20, Ms: 500})
	usageSvc.Record(usage.Event{KeyID: "k2", KeyName: "ci", Provider: "antigravity", Model: "gemini-3.8-flash", Status: 502, Err: "upstream_error"})

	authSvc := newTestAuthService(t)
	router := handler.NewRouter(ks, ms, nil, nil, nil, nil, nil, authSvc, usageSvc)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	resp, err := server.Client().Get(server.URL + "/api/usage?days=1")
	if err != nil {
		t.Fatalf("GET /api/usage: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	var sum struct {
		Days   int `json:"days"`
		Totals struct {
			Requests   int `json:"requests"`
			Errors     int `json:"errors"`
			In         int `json:"in"`
			Out        int `json:"out"`
			SavedBytes int `json:"saved_bytes"`
			AvgMs      int `json:"avg_ms"`
		} `json:"totals"`
		ByKey []struct {
			KeyID    string `json:"key_id"`
			Requests int    `json:"requests"`
		} `json:"by_key"`
		ByModel []struct {
			Provider string `json:"prov"`
			Model    string `json:"model"`
		} `json:"by_model"`
		ByDay []struct {
			Date     string `json:"date"`
			Requests int    `json:"requests"`
		} `json:"by_day"`
		Recent []struct {
			Model string `json:"model"`
		} `json:"recent"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sum); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if sum.Days != 1 {
		t.Errorf("days = %d, want 1", sum.Days)
	}
	if sum.Totals.Requests != 2 || sum.Totals.Errors != 1 {
		t.Errorf("requests/errors = %d/%d, want 2/1", sum.Totals.Requests, sum.Totals.Errors)
	}
	if sum.Totals.In != 100 || sum.Totals.Out != 20 {
		t.Errorf("in/out = %d/%d, want 100/20", sum.Totals.In, sum.Totals.Out)
	}
	if sum.Totals.AvgMs != 250 {
		t.Errorf("avg_ms = %d, want 250", sum.Totals.AvgMs)
	}
	if len(sum.ByKey) != 2 || len(sum.ByModel) != 2 {
		t.Errorf("by_key/by_model lengths = %d/%d, want 2/2", len(sum.ByKey), len(sum.ByModel))
	}
	if len(sum.ByDay) != 1 || sum.ByDay[0].Requests != 2 {
		t.Errorf("by_day = %+v, want one day with 2 requests", sum.ByDay)
	}
	if len(sum.Recent) != 2 || sum.Recent[0].Model != "gemini-3.8-flash" {
		t.Errorf("recent = %+v, want newest first", sum.Recent)
	}
}

func TestCavemanWorkflow(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "lun-caveman-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	cavemanSvc, err := caveman.NewService(tempDir)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	authSvc := newTestAuthService(t)
	router := handler.NewRouter(ks, ms, nil, nil, nil, cavemanSvc, nil, authSvc, nil)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	client := server.Client()

	// 1. GET /api/caveman status
	resp, err := client.Get(server.URL + "/api/caveman")
	if err != nil {
		t.Fatalf("GET /api/caveman: %v", err)
	}
	var statusResp caveman.StatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&statusResp); err != nil {
		t.Fatalf("decode caveman status: %v", err)
	}
	resp.Body.Close()

	if !statusResp.Enabled {
		t.Errorf("expected enabled to be true initially")
	}
	if statusResp.Mode != "caveman" {
		t.Errorf("expected mode caveman, got %s", statusResp.Mode)
	}
	if len(statusResp.AvailableModes) < 3 {
		t.Errorf("expected at least 3 available modes")
	}

	// 2. POST /api/caveman/test
	testPayload, _ := json.Marshal(map[string]string{
		"mode":        "ultracave",
		"user_prompt": "Why is React re-rendering constantly?",
	})
	resp, err = client.Post(server.URL+"/api/caveman/test", "application/json", bytes.NewReader(testPayload))
	if err != nil {
		t.Fatalf("POST /api/caveman/test: %v", err)
	}
	var testResult struct {
		Applied        bool   `json:"applied"`
		Mode           string `json:"mode"`
		InjectedPrompt string `json:"injected_prompt"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&testResult); err != nil {
		t.Fatalf("decode test response: %v", err)
	}
	resp.Body.Close()

	if !testResult.Applied {
		t.Errorf("expected test prompt to be applied")
	}
	if !strings.Contains(testResult.InjectedPrompt, "Ultracave is caveman") {
		t.Errorf("expected ultracave prompt in injected output")
	}

	// 3. PUT /api/caveman update config
	newMode := "ultracave"
	updatePayload, _ := json.Marshal(map[string]any{
		"mode": newMode,
	})
	req, _ := http.NewRequest("PUT", server.URL+"/api/caveman", bytes.NewReader(updatePayload))
	req.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("PUT /api/caveman: %v", err)
	}
	var updated caveman.StatusResponse
	_ = json.NewDecoder(resp.Body).Decode(&updated)
	resp.Body.Close()

	if updated.Mode != "ultracave" {
		t.Errorf("expected updated mode to be ultracave, got %s", updated.Mode)
	}
}

func TestPonytailWorkflow(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "lun-ponytail-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	ponytailSvc, err := ponytail.NewService(tempDir)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	authSvc := newTestAuthService(t)
	router := handler.NewRouter(ks, ms, nil, nil, nil, nil, ponytailSvc, authSvc, nil)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	client := server.Client()

	// 1. GET /api/ponytail status
	resp, err := client.Get(server.URL + "/api/ponytail")
	if err != nil {
		t.Fatalf("GET /api/ponytail: %v", err)
	}
	var statusResp ponytail.StatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&statusResp); err != nil {
		t.Fatalf("decode ponytail status: %v", err)
	}
	resp.Body.Close()

	if !statusResp.Enabled {
		t.Errorf("expected enabled to be true initially")
	}
	if statusResp.Mode != "full" {
		t.Errorf("expected mode full, got %s", statusResp.Mode)
	}
	if len(statusResp.AvailableModes) < 4 {
		t.Errorf("expected at least 4 available modes")
	}

	// 2. POST /api/ponytail/test
	testPayload, _ := json.Marshal(map[string]string{
		"mode":        "ultra",
		"user_prompt": "Build an enterprise abstraction layer for logging",
	})
	resp, err = client.Post(server.URL+"/api/ponytail/test", "application/json", bytes.NewReader(testPayload))
	if err != nil {
		t.Fatalf("POST /api/ponytail/test: %v", err)
	}
	var testResult struct {
		Applied        bool   `json:"applied"`
		Mode           string `json:"mode"`
		InjectedPrompt string `json:"injected_prompt"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&testResult); err != nil {
		t.Fatalf("decode test response: %v", err)
	}
	resp.Body.Close()

	if !testResult.Applied {
		t.Errorf("expected test prompt to be applied")
	}
	if !strings.Contains(testResult.InjectedPrompt, "maximum pushback") {
		t.Errorf("expected ultra prompt in injected output")
	}

	// 3. PUT /api/ponytail update config
	newMode := "lite"
	updatePayload, _ := json.Marshal(map[string]any{
		"mode": newMode,
	})
	req, _ := http.NewRequest("PUT", server.URL+"/api/ponytail", bytes.NewReader(updatePayload))
	req.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("PUT /api/ponytail: %v", err)
	}
	var updated ponytail.StatusResponse
	_ = json.NewDecoder(resp.Body).Decode(&updated)
	resp.Body.Close()

	if updated.Mode != "lite" {
		t.Errorf("expected updated mode to be lite, got %s", updated.Mode)
	}
}

// Test dynamic model sync for OpenCode and Antigravity
func TestDynamicModelSync(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "lun-sync-models-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Mock OpenCode upstream returning new dynamic models
	mockOpenCode := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "dynamic-model-alpha"},
				{"id": "muse-spark-1.3-contributor-free"},
			},
		})
	}))
	defer mockOpenCode.Close()

	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	agStore, _ := antigravity.NewAccountStore(tempDir)
	agClient := antigravity.NewClient(agStore, tempDir)

	vm := opencode.NewVersionManager(tempDir, time.Hour)
	ocClient := opencode.NewClient(mockOpenCode.URL, vm)
	mm := opencode.NewModelManager(tempDir, ocClient, time.Hour)
	ocClient.SetModelManager(mm)

	authSvc := newTestAuthService(t)
	router := handler.NewRouter(ks, ms, ocClient, agClient, nil, nil, nil, authSvc, nil)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	client := server.Client()

	// 1. Trigger OpenCode models refresh
	resp, err := client.Post(server.URL+"/api/providers/opencode/models/refresh", "application/json", nil)
	if err != nil {
		t.Fatalf("POST opencode models refresh: %v", err)
	}
	var ocRefresh struct {
		OK      bool `json:"ok"`
		Count   int  `json:"count"`
		Updated bool `json:"updated"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&ocRefresh)
	resp.Body.Close()

	if !ocRefresh.OK || ocRefresh.Count == 0 {
		t.Errorf("expected successful opencode model refresh, got %+v", ocRefresh)
	}

	// 2. Confirm dynamic model appears in /v1/models
	v1Resp, err := client.Get(server.URL + "/v1/models")
	if err != nil {
		t.Fatalf("GET /v1/models: %v", err)
	}
	var v1Data struct {
		Data []handler.ModelItem `json:"data"`
	}
	_ = json.NewDecoder(v1Resp.Body).Decode(&v1Data)
	v1Resp.Body.Close()

	foundDynamic := false
	for _, m := range v1Data.Data {
		if m.ID == "opencode/dynamic-model-alpha" {
			foundDynamic = true
			if m.Capabilities == nil {
				t.Errorf("expected capabilities to be enriched for dynamic model")
			}
			break
		}
	}
	if !foundDynamic {
		t.Errorf("expected opencode/dynamic-model-alpha to appear in /v1/models after refresh")
	}

	// 3. Antigravity catalog contains fallback models and exposes refresh
	agResp, err := client.Get(server.URL + "/api/providers/antigravity/models")
	if err != nil {
		t.Fatalf("GET antigravity models: %v", err)
	}
	var agData struct {
		Models []handler.ModelItem `json:"models"`
	}
	_ = json.NewDecoder(agResp.Body).Decode(&agData)
	agResp.Body.Close()

	if len(agData.Models) == 0 {
		t.Errorf("expected non-empty antigravity models list")
	}
}

func TestPasswordAuthWorkflow(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "lun-auth-workflow-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	authSvc, err := auth.NewService(tempDir)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	router := handler.NewRouter(ks, ms, nil, nil, nil, nil, nil, authSvc, nil)
	server := httptest.NewServer(router)
	defer server.Close()

	client := server.Client()

	// 1. Initial auth status: setup_required = true, auth_enabled = false
	statusResp, err := client.Get(server.URL + "/api/auth/status")
	if err != nil {
		t.Fatalf("GET /api/auth/status: %v", err)
	}
	var st handler.AuthStatusResponse
	_ = json.NewDecoder(statusResp.Body).Decode(&st)
	statusResp.Body.Close()

	if st.AuthEnabled || !st.SetupRequired {
		t.Fatalf("expected auth_enabled: false and setup_required: true initially, got %+v", st)
	}

	// 2. Setup initial password (too short should fail)
	shortPayload, _ := json.Marshal(map[string]string{"password": "12"})
	resp, _ := client.Post(server.URL+"/api/auth/setup", "application/json", bytes.NewReader(shortPayload))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on short password, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 3. Setup with valid password
	setupPayload, _ := json.Marshal(map[string]string{"password": "correct-horse-battery"})
	resp, err = client.Post(server.URL+"/api/auth/setup", "application/json", bytes.NewReader(setupPayload))
	if err != nil {
		t.Fatalf("POST /api/auth/setup: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on setup, got %d", resp.StatusCode)
	}
	var setupRes struct {
		Success bool   `json:"success"`
		Token   string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&setupRes)
	resp.Body.Close()

	if !setupRes.Success {
		t.Fatalf("expected success on setup, got %+v", setupRes)
	}
	// The session must arrive as an HttpOnly cookie, never as a body field that
	// any injected script could read.
	if setupRes.Token != "" {
		t.Fatalf("setup response must not echo a session token, got %q", setupRes.Token)
	}
	var sessionCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "lun_session" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || len(sessionCookie.Value) != 64 {
		t.Fatalf("expected 64-char lun_session cookie on setup")
	}
	if !sessionCookie.HttpOnly {
		t.Fatalf("session cookie must be HttpOnly")
	}

	// Check disk file: verify it is bcrypt hashed, not plaintext
	authFileContent, err := os.ReadFile(tempDir + "/auth.json")
	if err != nil {
		t.Fatalf("read auth.json: %v", err)
	}
	if strings.Contains(string(authFileContent), "correct-horse-battery") {
		t.Fatal("auth.json contains plaintext password! Must be hashed.")
	}
	if !strings.Contains(string(authFileContent), "$2a$") && !strings.Contains(string(authFileContent), "$2b$") {
		t.Fatal("auth.json does not contain bcrypt hash ($2a$ or $2b$)")
	}

	// 4. Try setup again: must return 400 already configured
	resp2, _ := client.Post(server.URL+"/api/auth/setup", "application/json", bytes.NewReader(setupPayload))
	if resp2.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on duplicate setup, got %d", resp2.StatusCode)
	}
	resp2.Body.Close()

	// 5. Unauthenticated request to protected endpoint /api/keys returns 401
	unauthClient := &http.Client{}
	keysResp, err := unauthClient.Get(server.URL + "/api/keys")
	if err != nil {
		t.Fatalf("GET /api/keys: %v", err)
	}
	if keysResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for /api/keys without session, got %d", keysResp.StatusCode)
	}
	keysResp.Body.Close()

	// 6. Public endpoint /api/health succeeds without auth
	healthResp, err := unauthClient.Get(server.URL + "/api/health")
	if err != nil || healthResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for /api/health, got %d", healthResp.StatusCode)
	}
	healthResp.Body.Close()

	// 7. Login with wrong password returns 401
	wrongLogin, _ := json.Marshal(map[string]string{"password": "wrongPassword123"})
	resp, _ = client.Post(server.URL+"/api/auth/login", "application/json", bytes.NewReader(wrongLogin))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong password, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 8. Login with correct password returns 200 and session token + cookie
	validLogin, _ := json.Marshal(map[string]string{"password": "correct-horse-battery"})
	resp, err = client.Post(server.URL+"/api/auth/login", "application/json", bytes.NewReader(validLogin))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on login, got %d", resp.StatusCode)
	}
	var loginRes struct {
		Success bool   `json:"success"`
		Token   string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&loginRes)

	// Check Set-Cookie header. The token rides only in the HttpOnly cookie.
	cookies := resp.Cookies()
	var loginCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == "lun_session" {
			loginCookie = c
			break
		}
	}
	resp.Body.Close()

	if loginRes.Token != "" {
		t.Fatalf("login response must not echo a session token, got %q", loginRes.Token)
	}
	if loginCookie == nil || len(loginCookie.Value) != 64 {
		t.Fatalf("expected 64-char lun_session cookie, got %+v", loginCookie)
	}
	if !loginCookie.HttpOnly {
		t.Fatalf("session cookie must be HttpOnly")
	}

	// 9. Authenticated request using Cookie header to /api/keys succeeds
	req, _ := http.NewRequest("GET", server.URL+"/api/keys", nil)
	req.AddCookie(loginCookie)
	keysResp2, err := unauthClient.Do(req)
	if err != nil || keysResp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK with session cookie, got %d", keysResp2.StatusCode)
	}
	keysResp2.Body.Close()

	// 10. Authenticated request using Authorization: Bearer <token> succeeds
	req2, _ := http.NewRequest("GET", server.URL+"/api/keys", nil)
	req2.Header.Set("Authorization", "Bearer "+loginCookie.Value)
	keysResp3, err := unauthClient.Do(req2)
	if err != nil || keysResp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK with Bearer session token, got %d", keysResp3.StatusCode)
	}
	keysResp3.Body.Close()

	// 11. Logout revokes session
	logoutReq, _ := http.NewRequest("POST", server.URL+"/api/auth/logout", nil)
	logoutReq.AddCookie(loginCookie)
	logoutResp, err := unauthClient.Do(logoutReq)
	if err != nil || logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on logout, got %d", logoutResp.StatusCode)
	}
	logoutResp.Body.Close()

	// Subsequent request with the logged-out token returns 401
	keysResp4, err := unauthClient.Do(req)
	if err != nil || keysResp4.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized after logout, got %d", keysResp4.StatusCode)
	}
	keysResp4.Body.Close()
}

func TestKiloCodeIntegration(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "lun-kilocode-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ks, _ := store.NewKeyStore(tempDir)
	ms, _ := store.NewModelStore(tempDir)
	kcStore, _ := kilocode.NewAccountStore(tempDir)
	kcClient := kilocode.NewClient(kcStore, tempDir)

	authSvc := newTestAuthService(t)
	router := handler.NewRouterWithAllProviders(ks, ms, nil, nil, nil, nil, kcClient, nil, nil, nil, authSvc, nil)
	server := httptest.NewServer(router)
	loginTestClient(t, server)
	defer server.Close()

	client := server.Client()

	// 1. Initial accounts should be empty
	resp, err := client.Get(server.URL + "/api/providers/kilocode/accounts")
	if err != nil {
		t.Fatalf("GET accounts: %v", err)
	}
	var listResp struct {
		Accounts []kilocode.Account `json:"accounts"`
		Count    int                `json:"count"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&listResp)
	resp.Body.Close()
	if listResp.Count != 0 {
		t.Errorf("expected 0 accounts initially, got %d", listResp.Count)
	}

	// 2. Pre-populate account in store
	testAcc := &kilocode.Account{
		Email:       "developer@kilocode.ai",
		OrgID:       "org_test123",
		AccessToken: "kc_secret_token_abcdef123456",
		IsActive:    true,
	}
	if err := kcStore.Save(testAcc); err != nil {
		t.Fatalf("Save account: %v", err)
	}

	// 3. List accounts and verify masked token
	resp, _ = client.Get(server.URL + "/api/providers/kilocode/accounts")
	_ = json.NewDecoder(resp.Body).Decode(&listResp)
	resp.Body.Close()
	if listResp.Count != 1 {
		t.Fatalf("expected 1 account in list, got %d", listResp.Count)
	}
	if listResp.Accounts[0].AccessToken == "kc_secret_token_abcdef123456" {
		t.Errorf("expected masked token, got unmasked")
	}

	// 4. GET /v1/models should contain kilocode/ models
	resp, err = client.Get(server.URL + "/v1/models")
	if err != nil {
		t.Fatalf("GET /v1/models: %v", err)
	}
	var modelsList struct {
		Data []handler.ModelItem `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&modelsList)
	resp.Body.Close()

	hasKilocodeModel := false
	for _, m := range modelsList.Data {
		if strings.HasPrefix(m.ID, "kilocode/") {
			hasKilocodeModel = true
			break
		}
	}
	if !hasKilocodeModel {
		t.Errorf("expected kilocode/ models in /v1/models")
	}

	// 5. Parity route GET /api/providers/kilo/free-models
	resp, err = client.Get(server.URL + "/api/providers/kilo/free-models")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK for /api/providers/kilo/free-models, got %v", resp)
	}
	resp.Body.Close()
}

// newTestAuthService returns an auth service with a configured password. Handler
// integration tests treat the router as an already-set-up install.
func newTestAuthService(t *testing.T) *auth.Service {
	t.Helper()
	svc, err := auth.NewService(t.TempDir())
	if err != nil {
		t.Fatalf("auth service: %v", err)
	}
	if err := svc.SetupPassword("test-password-123"); err != nil {
		t.Fatalf("setup password: %v", err)
	}
	return svc
}

// loginTestClient signs the test server client in. httptest hands out one shared
// *http.Client per server, so installing a jar here authenticates every later
// request made through server.Client().
func loginTestClient(t *testing.T, server *httptest.Server) {
	t.Helper()
	if server.Client().Jar == nil {
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatalf("cookie jar: %v", err)
		}
		server.Client().Jar = jar
	}
	body := bytes.NewReader([]byte(`{"password":"test-password-123"}`))
	resp, err := server.Client().Post(server.URL+"/api/auth/login", "application/json", body)
	if err != nil {
		t.Fatalf("test login: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("test login: status %d body %s", resp.StatusCode, raw)
	}
}
