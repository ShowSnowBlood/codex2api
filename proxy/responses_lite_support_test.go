package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/codex2api/auth"
	"github.com/tidwall/gjson"
)

// resetLearnedResponsesLiteSupport 清空学习表并注册恢复，避免测试间串味。
func resetLearnedResponsesLiteSupport(t *testing.T) {
	t.Helper()
	learnedResponsesLiteSupport.Lock()
	saved := learnedResponsesLiteSupport.bySlug
	learnedResponsesLiteSupport.bySlug = make(map[string]bool)
	learnedResponsesLiteSupport.Unlock()
	t.Cleanup(func() {
		learnedResponsesLiteSupport.Lock()
		learnedResponsesLiteSupport.bySlug = saved
		learnedResponsesLiteSupport.Unlock()
	})
}

func TestResponsesLiteSupportForModelBuiltinSeed(t *testing.T) {
	resetLearnedResponsesLiteSupport(t)

	tests := []struct {
		model        string
		wantSupports bool
		wantKnown    bool
	}{
		{model: "gpt-5.6-sol", wantSupports: true, wantKnown: true},
		{model: " GPT-5.6-TERRA ", wantSupports: true, wantKnown: true},
		{model: "codex-auto-review", wantSupports: true, wantKnown: true},
		{model: "gpt-5.5", wantSupports: false, wantKnown: true},
		{model: "gpt-5.4", wantSupports: false, wantKnown: true},
		{model: "gpt-5.7-nova", wantSupports: false, wantKnown: false},
		{model: "", wantSupports: false, wantKnown: false},
	}
	for _, tt := range tests {
		supports, known := responsesLiteSupportForModel(tt.model)
		if supports != tt.wantSupports || known != tt.wantKnown {
			t.Fatalf("responsesLiteSupportForModel(%q) = (%t,%t), want (%t,%t)",
				tt.model, supports, known, tt.wantSupports, tt.wantKnown)
		}
	}
}

func TestRecordResponsesLiteSupportFromManifest(t *testing.T) {
	resetLearnedResponsesLiteSupport(t)

	manifest := []byte(`{"models":[
		{"slug":"gpt-5.7-nova","use_responses_lite":true},
		{"slug":"gpt-5.6-sol","use_responses_lite":false},
		{"slug":"gpt-5.8-missing-flag"},
		{"slug":"gpt-5.8-bad-flag","use_responses_lite":"yes"},
		{"slug":"","use_responses_lite":true}
	]}`)
	RecordResponsesLiteSupportFromManifest(manifest)

	if supports, known := responsesLiteSupportForModel("gpt-5.7-nova"); !known || !supports {
		t.Fatalf("gpt-5.7-nova = (%t,%t), want learned true", supports, known)
	}
	// 清单是上游真值，学习结果覆盖内置种子。
	if supports, known := responsesLiteSupportForModel("gpt-5.6-sol"); !known || supports {
		t.Fatalf("gpt-5.6-sol = (%t,%t), want learned override to false", supports, known)
	}
	// 字段缺失/非布尔的条目保持未知。
	if _, known := responsesLiteSupportForModel("gpt-5.8-missing-flag"); known {
		t.Fatalf("gpt-5.8-missing-flag should stay unknown")
	}
	if _, known := responsesLiteSupportForModel("gpt-5.8-bad-flag"); known {
		t.Fatalf("gpt-5.8-bad-flag should stay unknown")
	}

	// 非法/空清单不 panic、不改状态。
	RecordResponsesLiteSupportFromManifest(nil)
	RecordResponsesLiteSupportFromManifest([]byte(`{"models":"nope"}`))
}

func TestGateResponsesLiteForModel(t *testing.T) {
	resetLearnedResponsesLiteSupport(t)

	tests := []struct {
		name      string
		requested bool
		body      []byte
		want      bool
	}{
		{name: "not requested stays off", requested: false, body: []byte(`{"model":"gpt-5.6-sol"}`), want: false},
		{name: "known non-lite model strips signal", requested: true, body: []byte(`{"model":"gpt-5.5"}`), want: false},
		{name: "known lite model keeps signal", requested: true, body: []byte(`{"model":"gpt-5.6-sol"}`), want: true},
		{name: "unknown model passes through", requested: true, body: []byte(`{"model":"gpt-5.7-nova"}`), want: true},
		{name: "missing model passes through", requested: true, body: []byte(`{}`), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := gateResponsesLiteForModel(tt.requested, tt.body); got != tt.want {
				t.Fatalf("gateResponsesLiteForModel(%t, %s) = %t, want %t", tt.requested, tt.body, got, tt.want)
			}
		})
	}
}

// 回归 issue「请求 gpt-5.5 报 This model is not supported when using
// X-OpenAI-Internal-Codex-Responses-Lite」：下游对 lite 模型发信号，模型被网关
// 改写成非 lite 模型后，信号必须在发出前剥离，而不是原样透传给上游触发 400。
func TestOpenAIResponsesExecutorsStripLiteForKnownNonLiteModel(t *testing.T) {
	resetLearnedResponsesLiteSupport(t)

	type result struct {
		path string
		lite string
	}
	results := make(chan result, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		results <- result{path: r.URL.Path, lite: r.Header.Get(codexResponsesLiteHeader)}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_test"}`))
	}))
	t.Cleanup(server.Close)

	account := &auth.Account{
		DBID:         77,
		UpstreamType: auth.UpstreamOpenAIResponses,
		BaseURL:      server.URL,
		APIKey:       "relay-token",
	}
	downstreamHeaders := make(http.Header)
	downstreamHeaders.Set(codexResponsesLiteHeader, "true")

	resp, err := ExecuteOpenAIResponsesRequest(context.Background(), account, []byte(`{"model":"gpt-5.5"}`), "", downstreamHeaders)
	if err != nil {
		t.Fatalf("ExecuteOpenAIResponsesRequest() error = %v", err)
	}
	resp.Body.Close()

	resp, err = ExecuteOpenAIResponsesCompactRequest(context.Background(), account, []byte(`{"model":"gpt-5.5"}`), "", downstreamHeaders)
	if err != nil {
		t.Fatalf("ExecuteOpenAIResponsesCompactRequest() error = %v", err)
	}
	resp.Body.Close()

	for range 2 {
		got := <-results
		if got.lite != "" {
			t.Fatalf("%s forwarded %s = %q for non-lite model, want stripped", got.path, codexResponsesLiteHeader, got.lite)
		}
	}
	if got := downstreamHeaders.Get(codexResponsesLiteHeader); got != "true" {
		t.Fatalf("caller headers were mutated: %q", got)
	}
}

// 回归上游错误「X-OpenAI-Internal-Codex-Responses-Lite requires
// parallel_tool_calls to be false」：Lite 约束必须覆盖 relay、relay compact
// 和官方 compact 三条 HTTP 出站路径，而不能只覆盖 ExecuteRequest。
func TestResponsesLiteHTTPExecutorsNormalizeRequiredFields(t *testing.T) {
	resetLearnedResponsesLiteSupport(t)

	type result struct {
		path   string
		body   []byte
		lite   string
		status int
	}
	results := make(chan result, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		lite := r.Header.Get(codexResponsesLiteHeader)
		status := http.StatusOK
		parallel := gjson.GetBytes(body, "parallel_tool_calls")
		contextValue := gjson.GetBytes(body, "reasoning.context").String()
		if lite == "true" && (!parallel.Exists() || parallel.Bool() || contextValue != "all_turns") {
			status = http.StatusBadRequest
		}
		results <- result{path: r.URL.Path, body: append([]byte(nil), body...), lite: lite, status: status}
		if status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"parallel_tool_calls must be false for Responses Lite"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_test"}`))
	}))
	t.Cleanup(server.Close)

	previousResin := resinCfg.Load()
	t.Cleanup(func() {
		resinCfg.Store(previousResin)
		clientPool.Delete("resin|990001")
	})
	SetResinConfig(&ResinConfig{BaseURL: server.URL, PlatformName: "lite-regression"})
	clientPool.Delete("resin|990001")

	relayAccount := &auth.Account{
		DBID:         990002,
		UpstreamType: auth.UpstreamOpenAIResponses,
		BaseURL:      server.URL,
		APIKey:       "relay-token",
	}
	nativeAccount := &auth.Account{DBID: 990001, AccessToken: "access-token", AccountID: "acct-990001"}
	headers := make(http.Header)
	headers.Set(codexResponsesLiteHeader, "true")
	liteBody := []byte(`{"model":"gpt-5.6-sol","parallel_tool_calls":true,"reasoning":{"context":"auto"}}`)
	cloneBody := func() []byte { return append([]byte(nil), liteBody...) }
	call := func(name string, fn func() (*http.Response, error)) {
		t.Helper()
		resp, err := fn()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if resp == nil {
			t.Fatalf("%s: nil response", name)
		}
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			t.Fatalf("%s: status = %d, body = %s", name, resp.StatusCode, body)
		}
		_ = resp.Body.Close()
	}

	call("relay responses", func() (*http.Response, error) {
		return ExecuteOpenAIResponsesRequest(context.Background(), relayAccount, cloneBody(), "", headers.Clone())
	})
	call("relay compact", func() (*http.Response, error) {
		return ExecuteOpenAIResponsesCompactRequest(context.Background(), relayAccount, cloneBody(), "", headers.Clone())
	})
	call("native compact", func() (*http.Response, error) {
		return ExecuteCompactRequest(context.Background(), nativeAccount, cloneBody(), "", "", "api-key", nil, headers.Clone())
	})

	for range 3 {
		got := <-results
		if got.status != http.StatusOK || got.lite != "true" {
			t.Fatalf("Lite request to %s was not accepted: status=%d lite=%q body=%s", got.path, got.status, got.lite, got.body)
		}
		if parallel := gjson.GetBytes(got.body, "parallel_tool_calls"); !parallel.Exists() || parallel.Bool() {
			t.Fatalf("Lite request to %s forwarded parallel_tool_calls=%s, want false", got.path, parallel.Raw)
		}
		contextGot := gjson.GetBytes(got.body, "reasoning.context").String()
		if contextGot != "all_turns" {
			t.Fatalf("Lite request to %s forwarded reasoning.context=%q, want all_turns", got.path, contextGot)
		}
	}
}

// 回归「Codex 会话未挂载 image_gen 时，网关注入的 hosted image_generation 在
// Responses Lite + HTTP 出站归一化中被删除」：真实生图轮次必须降级为标准
// Responses HTTP，请求头不再携带 Lite 信号，同时保留图片工具与桥接 instructions。
func TestExecuteOpenAIResponsesRequestUsesStandardHTTPForHostedImageGeneration(t *testing.T) {
	resetLearnedResponsesLiteSupport(t)

	type capturedRequest struct {
		body []byte
		lite string
	}
	captured := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readUpstreamRequestBody(r)
		_ = r.Body.Close()
		captured <- capturedRequest{
			body: append([]byte(nil), body...),
			lite: r.Header.Get(codexResponsesLiteHeader),
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_image"}`))
	}))
	t.Cleanup(server.Close)

	account := &auth.Account{
		DBID:         990003,
		UpstreamType: auth.UpstreamOpenAIResponses,
		BaseURL:      server.URL,
		APIKey:       "relay-token",
	}
	headers := make(http.Header)
	headers.Set(codexResponsesLiteHeader, "true")
	body, err := json.Marshal(map[string]any{
		"model":        "gpt-5.6-sol",
		"input":        "生成一张老鹰图片",
		"tools":        []any{map[string]any{"type": "image_generation", "model": "gpt-image-2"}},
		"instructions": codexImageGenerationBridgeText,
	})
	if err != nil {
		t.Fatalf("marshal request body: %v", err)
	}

	resp, err := ExecuteOpenAIResponsesRequest(context.Background(), account, body, "", headers)
	if err != nil {
		t.Fatalf("ExecuteOpenAIResponsesRequest() error = %v", err)
	}
	_ = resp.Body.Close()

	got := <-captured
	if got.lite != "" {
		t.Fatalf("hosted image request forwarded %s = %q, want standard Responses HTTP", codexResponsesLiteHeader, got.lite)
	}
	if !gjson.GetBytes(got.body, `tools.#(type=="image_generation")`).Exists() {
		t.Fatalf("hosted image_generation tool was stripped: %s", got.body)
	}
	if instructions := gjson.GetBytes(got.body, "instructions").String(); !strings.Contains(instructions, codexImageGenerationBridgeMarker) {
		t.Fatalf("image bridge instructions were stripped: %s", got.body)
	}
	if marker := gjson.GetBytes(got.body, codexResponsesLiteWSMetadataPath); marker.Exists() {
		t.Fatalf("standard image request retained WS Lite metadata: %s", got.body)
	}
}

// ExecuteRequest 是官方 Codex OAuth 账号的主路径。即使调用方误传 useWebsocket=true，
// 真实 hosted 生图轮次也必须在执行器内兜底强制 HTTP，避免大图走 WS 卡死。
func TestExecuteRequestForcesStandardHTTPForHostedImageGeneration(t *testing.T) {
	resetLearnedResponsesLiteSupport(t)

	previousResin := resinCfg.Load()
	t.Cleanup(func() {
		resinCfg.Store(previousResin)
		clientPool.Delete("resin|990004")
	})

	type capturedRequest struct {
		body []byte
		lite string
	}
	captured := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readUpstreamRequestBody(r)
		_ = r.Body.Close()
		captured <- capturedRequest{
			body: append([]byte(nil), body...),
			lite: r.Header.Get(codexResponsesLiteHeader),
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_image"}`))
	}))
	t.Cleanup(server.Close)
	SetResinConfig(&ResinConfig{BaseURL: server.URL, PlatformName: "image-lite-regression"})
	clientPool.Delete("resin|990004")

	wsCalled := false
	previousWSExec := WebsocketExecuteFunc
	WebsocketExecuteFunc = func(ctx context.Context, account *auth.Account, requestBody []byte, sessionID string, proxyOverride string, apiKey string, deviceCfg *DeviceProfileConfig, headers http.Header, poolRouteKey string) (*http.Response, error) {
		wsCalled = true
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	t.Cleanup(func() { WebsocketExecuteFunc = previousWSExec })

	headers := make(http.Header)
	headers.Set(codexResponsesLiteHeader, "true")
	body, err := json.Marshal(map[string]any{
		"model":        "gpt-5.6-sol",
		"input":        "生成一张老鹰图片",
		"tools":        []any{map[string]any{"type": "image_generation", "model": "gpt-image-2"}},
		"instructions": codexImageGenerationBridgeText,
	})
	if err != nil {
		t.Fatalf("marshal request body: %v", err)
	}
	account := &auth.Account{DBID: 990004, AccessToken: "access-token", AccountID: "acct-990004"}

	resp, err := ExecuteRequest(context.Background(), account, body, "", "", "sk-test", nil, headers, true)
	if err != nil {
		t.Fatalf("ExecuteRequest() error = %v", err)
	}
	_ = resp.Body.Close()
	if wsCalled {
		t.Fatal("hosted image request used WebSocket upstream, want HTTP")
	}

	got := <-captured
	if got.lite != "" {
		t.Fatalf("hosted image request forwarded %s = %q, want standard Responses HTTP", codexResponsesLiteHeader, got.lite)
	}
	if !gjson.GetBytes(got.body, `tools.#(type=="image_generation")`).Exists() {
		t.Fatalf("hosted image_generation tool was stripped: %s", got.body)
	}
	if instructions := gjson.GetBytes(got.body, "instructions").String(); !strings.Contains(instructions, codexImageGenerationBridgeMarker) {
		t.Fatalf("image bridge instructions were stripped: %s", got.body)
	}
}

// stubWebsocketExecute 桩掉 WS 执行器并捕获帧体/握手头，t.Cleanup 自动还原。
func stubWebsocketExecute(t *testing.T, capturedBody *[]byte, capturedHeaders *http.Header) {
	t.Helper()
	previousExec := WebsocketExecuteFunc
	t.Cleanup(func() { WebsocketExecuteFunc = previousExec })
	WebsocketExecuteFunc = func(ctx context.Context, account *auth.Account, requestBody []byte, sessionID string, proxyOverride string, apiKey string, deviceCfg *DeviceProfileConfig, headers http.Header, poolRouteKey string) (*http.Response, error) {
		*capturedBody = append([]byte(nil), requestBody...)
		if headers != nil {
			*capturedHeaders = headers.Clone()
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
	}
}

// 锁死 ExecuteRequest 的门禁位置（headline 修复路径，issue「gpt-5.5 + lite 必 400」）：
// 下游带 lite 信号、模型已被入口映射改写成已知非 lite 模型时，WS 帧体不得携带
// 标记、HTTP 请求不得携带 lite 头。若门禁被移到 payload 规则改写之前或从任一
// 传输分支上掉线，本测试失败。
func TestExecuteRequestGateStripsLiteOnBothTransports(t *testing.T) {
	resetLearnedResponsesLiteSupport(t)

	downstream := make(http.Header)
	downstream.Set(codexResponsesLiteHeader, "true")
	account := &auth.Account{DBID: 9, AccessToken: "at-9", AccountID: "acct-9"}

	// WS 路径
	var wsBody []byte
	wsHeaders := make(http.Header)
	stubWebsocketExecute(t, &wsBody, &wsHeaders)
	resp, err := ExecuteRequest(context.Background(), account, []byte(`{"model":"gpt-5.5","input":"hi"}`), "", "", "sk-test", nil, downstream, true)
	if err != nil {
		t.Fatalf("ExecuteRequest(ws) error = %v", err)
	}
	resp.Body.Close()
	if marker := gjson.GetBytes(wsBody, codexResponsesLiteWSMetadataPath); marker.Exists() {
		t.Fatalf("WS frame retained lite marker for non-lite model: %s", wsBody)
	}
	if got := wsHeaders.Get(codexResponsesLiteHeader); got != "" {
		t.Fatalf("WS handshake headers carried %s = %q, want stripped", codexResponsesLiteHeader, got)
	}

	// HTTP 路径（Resin 反代指向测试服务器）
	liteHeader := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		liteHeader <- r.Header.Get(codexResponsesLiteHeader)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_test"}`))
	}))
	t.Cleanup(server.Close)
	SetResinConfig(&ResinConfig{BaseURL: server.URL, PlatformName: "test"})
	t.Cleanup(func() { SetResinConfig(nil) })

	resp, err = ExecuteRequest(context.Background(), account, []byte(`{"model":"gpt-5.5","input":"hi"}`), "", "", "sk-test", nil, downstream, false)
	if err != nil {
		t.Fatalf("ExecuteRequest(http) error = %v", err)
	}
	resp.Body.Close()
	if got := <-liteHeader; got != "" {
		t.Fatalf("HTTP upstream received %s = %q for non-lite model, want stripped", codexResponsesLiteHeader, got)
	}
}

// 锁死 lite 签名在 payload 规则改写之后采集：规则给 lite 能力模型注入的 WS 标记
// 必须到达上游帧体。若签名回退到规则前采集，注入会被 prepare 的清理分支静默删除。
func TestExecuteRequestPayloadRuleInjectedLiteMarkerSurvives(t *testing.T) {
	resetLearnedResponsesLiteSupport(t)
	withPayloadRules(t, `{"override":[{"models":["gpt-5.6-sol"],"params":{"client_metadata.ws_request_header_x_openai_internal_codex_responses_lite":"true"}}]}`)

	var wsBody []byte
	wsHeaders := make(http.Header)
	stubWebsocketExecute(t, &wsBody, &wsHeaders)

	account := &auth.Account{DBID: 9, AccessToken: "at-9", AccountID: "acct-9"}
	resp, err := ExecuteRequest(context.Background(), account, []byte(`{"model":"gpt-5.6-sol","input":"hi"}`), "", "", "sk-test", nil, http.Header{}, true)
	if err != nil {
		t.Fatalf("ExecuteRequest(ws) error = %v", err)
	}
	resp.Body.Close()
	if got := gjson.GetBytes(wsBody, codexResponsesLiteWSMetadataPath).String(); got != "true" {
		t.Fatalf("rule-injected lite marker lost on WS frame: %s", wsBody)
	}
}
