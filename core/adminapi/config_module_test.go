package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/db"
)

type fakeHotApplier struct {
	gotRevision uint64
	result      HotApplyResult
}

func (f *fakeHotApplier) ApplyActivation(
	_ context.Context,
	revisionID uint64,
	_ *config.RuntimeConfig,
) HotApplyResult {
	f.gotRevision = revisionID
	return f.result
}

type moduleAdminFixture struct {
	handler        http.Handler
	admin          *Server
	service        *config.Service
	store          db.IConfig
	storage        db.IStorage
	authKey        []byte
	activeRevision uint64
	workspace      string
}

func TestAdminAPIConfigModuleReplacesCandidateAndActivates(t *testing.T) {
	fixture := newModuleAdminFixture(t, 1)

	getResp := doSignedHandlerRequest(
		t,
		fixture.handler,
		http.MethodGet,
		"/admin/v1/config/agents",
		nil,
		fixture.authKey,
		"",
	)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET agents status = %d", getResp.StatusCode)
	}
	if got := getResp.Header.Get("ETag"); got != fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision)) {
		t.Fatalf("GET agents ETag = %q", got)
	}
	if got := getResp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("GET agents Cache-Control = %q", got)
	}
	var getBody struct {
		Data struct {
			Module            string          `json:"module"`
			Value             json.RawMessage `json:"value"`
			ConfiguredSecrets []string        `json:"configuredSecrets"`
			ActiveRevision    uint64          `json:"activeRevision"`
			RunningRevision   uint64          `json:"runningRevision"`
			PendingRestart    bool            `json:"pendingRestart"`
			ETag              string          `json:"etag"`
		} `json:"data"`
	}
	decodeResponse(t, getResp, &getBody)
	if getBody.Data.Module != config.ModuleAgents ||
		getBody.Data.ActiveRevision != fixture.activeRevision ||
		getBody.Data.RunningRevision != 1 ||
		getBody.Data.PendingRestart ||
		getBody.Data.ETag != fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision)) {
		t.Fatalf("GET agents data = %#v", getBody.Data)
	}
	if !containsString(getBody.Data.ConfiguredSecrets, "providers.openai.api_key") {
		t.Fatalf("configuredSecrets = %#v", getBody.Data.ConfiguredSecrets)
	}
	var agents config.AgentsModule
	if err := json.Unmarshal(getBody.Data.Value, &agents); err != nil {
		t.Fatal(err)
	}
	if len(agents.Agents) != 1 || agents.Agents[0].Name != "main" {
		t.Fatalf("agents module = %#v", agents)
	}

	putBody := map[string]any{
		"value": map[string]any{
			"agent": "main",
			"agents": []any{map[string]any{
				"name":     "main",
				"provider": "openai",
				"model":    "gpt-5-mini",
				"mcp":      []string{"tools"},
			}},
		},
		"note": "change agent model",
	}
	putResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/agents",
		putBody,
		fixture.authKey,
		fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision)),
	)
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT agents status = %d", putResp.StatusCode)
	}
	var putResult struct {
		Data struct {
			Revision       uint64 `json:"revision"`
			ActiveRevision uint64 `json:"activeRevision"`
			PendingRestart bool   `json:"pendingRestart"`
		} `json:"data"`
	}
	decodeResponse(t, putResp, &putResult)
	if putResult.Data.Revision <= fixture.activeRevision {
		t.Fatalf("candidate revision = %d", putResult.Data.Revision)
	}
	if putResult.Data.ActiveRevision != fixture.activeRevision {
		t.Fatalf("active revision changed before activation: %#v", putResult.Data)
	}
	activeBeforeActivation, err := fixture.service.ActiveRevision(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if activeBeforeActivation != fixture.activeRevision {
		t.Fatalf("active before activation = %d, want %d", activeBeforeActivation, fixture.activeRevision)
	}
	candidateGet := doSignedHandlerRequest(
		t,
		fixture.handler,
		http.MethodGet,
		"/admin/v1/config/agents",
		nil,
		fixture.authKey,
		"",
	)
	var candidateBody struct {
		Data struct {
			Revision          uint64 `json:"revision"`
			ActiveRevision    uint64 `json:"activeRevision"`
			CandidateRevision uint64 `json:"candidateRevision"`
			ETag              string `json:"etag"`
		} `json:"data"`
	}
	decodeResponse(t, candidateGet, &candidateBody)
	if candidateBody.Data.Revision != putResult.Data.Revision ||
		candidateBody.Data.CandidateRevision != putResult.Data.Revision ||
		candidateBody.Data.ActiveRevision != fixture.activeRevision ||
		candidateBody.Data.ETag != fmt.Sprintf("%q", fmt.Sprint(putResult.Data.Revision)) {
		t.Fatalf("candidate GET data = %#v", candidateBody.Data)
	}

	candidate, err := fixture.service.Load(t.Context(), putResult.Data.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if candidate.Agents[0].Model != "gpt-5-mini" {
		t.Fatalf("candidate agent model = %q", candidate.Agents[0].Model)
	}
	if candidate.Providers["openai"].APIKey != testProviderSecret {
		t.Fatal("candidate did not inherit provider secret")
	}
	if len(candidate.MCP) != 1 || candidate.MCP[0].Name != "tools" ||
		candidate.WebSocket == nil || !candidate.WebSocket.Enabled {
		t.Fatalf("candidate replaced non-target modules: %#v", candidate)
	}

	missingIfMatch := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/agents",
		putBody,
		fixture.authKey,
		"",
	)
	assertAdminError(t, missingIfMatch, http.StatusConflict, "config_version_conflict")
	staleResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/agents",
		putBody,
		fixture.authKey,
		fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision-1)),
	)
	assertAdminError(t, staleResp, http.StatusConflict, "config_version_conflict")

	activateResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPost,
		fmt.Sprintf("/admin/v1/config/revisions/%d/activate", putResult.Data.Revision),
		map[string]any{"note": "activate candidate"},
		fixture.authKey,
		fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision)),
	)
	if activateResp.StatusCode != http.StatusOK {
		t.Fatalf("activate status = %d", activateResp.StatusCode)
	}
	var activateResult struct {
		Data struct {
			ActiveRevision  uint64 `json:"activeRevision"`
			RunningRevision uint64 `json:"runningRevision"`
			PendingRestart  bool   `json:"pendingRestart"`
			ApplyMode       string `json:"applyMode"`
		} `json:"data"`
	}
	decodeResponse(t, activateResp, &activateResult)
	if activateResult.Data.ActiveRevision != putResult.Data.Revision ||
		activateResult.Data.RunningRevision != 1 ||
		!activateResult.Data.PendingRestart ||
		activateResult.Data.ApplyMode != "restart" {
		t.Fatalf("activate data = %#v", activateResult.Data)
	}
	activeAfter, err := fixture.service.ActiveRevision(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if activeAfter != putResult.Data.Revision {
		t.Fatalf("active after activation = %d, want %d", activeAfter, putResult.Data.Revision)
	}
	staleActivate := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPost,
		fmt.Sprintf("/admin/v1/config/revisions/%d/activate", putResult.Data.Revision),
		nil,
		fixture.authKey,
		fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision)),
	)
	assertAdminError(t, staleActivate, http.StatusConflict, "config_version_conflict")
}

func TestAdminAPIConfigRevisionHistoryOmitsPayloadAndMarksRunning(t *testing.T) {
	fixture := newModuleAdminFixture(t, 1)
	ifMatch := fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision))
	putResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/agents",
		map[string]any{
			"value": map[string]any{
				"agent": "main",
				"agents": []any{map[string]any{
					"name":     "main",
					"provider": "openai",
					"model":    "gpt-5-mini",
				}},
			},
			"note": "history candidate",
		},
		fixture.authKey,
		ifMatch,
	)
	candidateRevision := revisionFromPut(t, putResp)

	resp := doSignedHandlerRequest(
		t,
		fixture.handler,
		http.MethodGet,
		"/admin/v1/config/revisions",
		nil,
		fixture.authKey,
		"",
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET revisions status = %d, body = %s", resp.StatusCode, readResponseBody(t, resp))
	}
	var body struct {
		Data struct {
			Revisions []struct {
				Revision  uint64    `json:"revision"`
				CreatedAt time.Time `json:"createdAt"`
				Note      string    `json:"note"`
				CreatedBy string    `json:"createdBy"`
				Active    bool      `json:"active"`
				Running   bool      `json:"running"`
			} `json:"revisions"`
			ActiveRevision  uint64 `json:"activeRevision"`
			RunningRevision uint64 `json:"runningRevision"`
			PendingRestart  bool   `json:"pendingRestart"`
		} `json:"data"`
	}
	decodeResponse(t, resp, &body)
	if len(body.Data.Revisions) != 2 ||
		body.Data.Revisions[0].Revision != candidateRevision ||
		body.Data.Revisions[0].Note != "history candidate" ||
		body.Data.Revisions[0].Active ||
		body.Data.Revisions[0].Running ||
		body.Data.Revisions[1].Revision != fixture.activeRevision ||
		!body.Data.Revisions[1].Active ||
		!body.Data.Revisions[1].Running ||
		body.Data.ActiveRevision != fixture.activeRevision ||
		body.Data.RunningRevision != 1 ||
		body.Data.PendingRestart {
		t.Fatalf("revision history = %#v", body.Data)
	}
	for _, revision := range body.Data.Revisions {
		if revision.CreatedAt.IsZero() || revision.CreatedBy != config.AdminActor {
			t.Fatalf("revision summary lacks immutable metadata: %#v", revision)
		}
	}

	rawResp := doSignedHandlerRequest(
		t,
		fixture.handler,
		http.MethodGet,
		"/admin/v1/config/revisions",
		nil,
		fixture.authKey,
		"",
	)
	raw := readResponseBody(t, rawResp)
	if strings.Contains(raw, testProviderSecret) || strings.Contains(raw, `"payload"`) {
		t.Fatalf("revision history leaked payload: %s", raw)
	}
}

func TestAdminAPIConfigRuntimeTwinRunnerSecretFlow(t *testing.T) {
	fixture := newModuleAdminFixture(t, 1, func(runtime *config.RuntimeConfig) {
		runtime.TwinRunner = &config.TwinRunnerConfig{Enabled: false}
	})
	ifMatch := fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision))

	getRuntimeModule := func() (config.RuntimeModule, []string, string) {
		t.Helper()
		resp := doSignedHandlerRequest(
			t,
			fixture.handler,
			http.MethodGet,
			"/admin/v1/config/runtime",
			nil,
			fixture.authKey,
			"",
		)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET runtime status = %d", resp.StatusCode)
		}
		raw := readResponseBody(t, resp)
		var body struct {
			Data struct {
				Value             config.RuntimeModule `json:"value"`
				ConfiguredSecrets []string             `json:"configuredSecrets"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			t.Fatalf("decode runtime module: %v", err)
		}
		return body.Data.Value, body.Data.ConfiguredSecrets, raw
	}

	runtimeValue, secrets, _ := getRuntimeModule()
	if runtimeValue.TwinRunner == nil ||
		runtimeValue.TwinRunner.Enabled ||
		runtimeValue.TwinRunner.ReadyTimeoutSeconds != 10 ||
		runtimeValue.TwinRunner.IdleCloseMinutes != 10 ||
		runtimeValue.TwinRunner.RequestTimeoutSeconds != 15 {
		t.Fatalf("default twin_runner = %+v", runtimeValue.TwinRunner)
	}
	if containsString(secrets, "twin_runner.secret") {
		t.Fatalf("unexpected initial twin_runner secret: %#v", secrets)
	}

	// enabled=true 时缺少 base_url 返回字段级校验错误。
	invalid := runtimeValue
	invalid.TwinRunner = &config.TwinRunnerConfig{
		Enabled:               true,
		ReadyTimeoutSeconds:   10,
		IdleCloseMinutes:      10,
		RequestTimeoutSeconds: 15,
	}
	resp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/runtime",
		map[string]any{"value": invalid, "note": "missing base url"},
		fixture.authKey,
		ifMatch,
	)
	assertTwinRunnerFieldError(t, resp, "twin_runner.base_url")

	// enabled=true 时缺少 secret 返回字段级校验错误。
	invalid.TwinRunner.BaseURL = "http://127.0.0.1:8770"
	resp = doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/runtime",
		map[string]any{"value": invalid, "note": "missing secret"},
		fixture.authKey,
		ifMatch,
	)
	assertTwinRunnerFieldError(t, resp, "twin_runner.secret")

	// 时长非正同样返回字段级校验错误。
	invalid.TwinRunner.ReadyTimeoutSeconds = 0
	resp = doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/runtime",
		map[string]any{
			"value": invalid,
			"secrets": map[string]string{
				"twin_runner.secret": "runner-api-secret",
			},
			"note": "invalid timeout",
		},
		fixture.authKey,
		ifMatch,
	)
	assertTwinRunnerFieldError(t, resp, "twin_runner.ready_timeout_seconds")

	// 合法配置：通过 secrets 写入 secret，候选与字段表同步落库。
	runtimeValue.TwinRunner = &config.TwinRunnerConfig{
		Enabled:               true,
		BaseURL:               "http://127.0.0.1:8770",
		ReadyTimeoutSeconds:   12,
		IdleCloseMinutes:      13,
		RequestTimeoutSeconds: 14,
	}
	putResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/runtime",
		map[string]any{
			"value": runtimeValue,
			"secrets": map[string]string{
				"twin_runner.secret": "runner-api-secret",
			},
			"note": "enable twin runner",
		},
		fixture.authKey,
		ifMatch,
	)
	candidate := revisionFromPut(t, putResp)

	candidateRuntime, err := fixture.service.Load(t.Context(), candidate)
	if err != nil {
		t.Fatal(err)
	}
	if candidateRuntime.TwinRunner == nil ||
		!candidateRuntime.TwinRunner.Enabled ||
		candidateRuntime.TwinRunner.Secret != "runner-api-secret" ||
		candidateRuntime.TwinRunner.BaseURL != "http://127.0.0.1:8770" ||
		candidateRuntime.TwinRunner.ReadyTimeoutSeconds != 12 ||
		candidateRuntime.TwinRunner.IdleCloseMinutes != 13 ||
		candidateRuntime.TwinRunner.RequestTimeoutSeconds != 14 {
		t.Fatalf("candidate twin_runner = %+v", candidateRuntime.TwinRunner)
	}

	var runtimeRow db.ConfigRuntime
	if err := fixture.storage.GetDB().First(&runtimeRow, 1).Error; err != nil {
		t.Fatal(err)
	}
	if !runtimeRow.TwinRunnerEnabled ||
		runtimeRow.TwinRunnerBaseURL != "http://127.0.0.1:8770" ||
		!strings.HasPrefix(runtimeRow.TwinRunnerSecretCiphertext, "v1:") ||
		strings.Contains(runtimeRow.TwinRunnerSecretCiphertext, "runner-api-secret") ||
		runtimeRow.TwinRunnerReadyTimeoutSeconds != 12 ||
		runtimeRow.TwinRunnerIdleCloseMinutes != 13 ||
		runtimeRow.TwinRunnerRequestTimeoutSeconds != 14 {
		t.Fatalf("config_runtime twin runner row = %+v", runtimeRow)
	}

	runtimeValue, secrets, raw := getRuntimeModule()
	if runtimeValue.TwinRunner == nil ||
		runtimeValue.TwinRunner.Secret != config.RedactedSecret ||
		!containsString(secrets, "twin_runner.secret") {
		t.Fatalf("GET runtime twin_runner = %+v, secrets = %#v", runtimeValue.TwinRunner, secrets)
	}
	if strings.Contains(raw, "runner-api-secret") {
		t.Fatalf("GET runtime leaked twin runner secret: %s", raw)
	}

	// 激活并重新读取，字段保留且 Secret 仍脱敏。
	activateResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPost,
		fmt.Sprintf("/admin/v1/config/revisions/%d/activate", candidate),
		map[string]any{"note": "activate twin runner"},
		fixture.authKey,
		ifMatch,
	)
	if activateResp.StatusCode != http.StatusOK {
		t.Fatalf("activate status = %d", activateResp.StatusCode)
	}
	ifMatch = fmt.Sprintf("%q", fmt.Sprint(candidate))
	runtimeValue, secrets, _ = getRuntimeModule()
	if runtimeValue.TwinRunner == nil ||
		!runtimeValue.TwinRunner.Enabled ||
		runtimeValue.TwinRunner.BaseURL != "http://127.0.0.1:8770" ||
		runtimeValue.TwinRunner.Secret != config.RedactedSecret ||
		!containsString(secrets, "twin_runner.secret") {
		t.Fatalf("reloaded twin_runner = %+v, secrets = %#v", runtimeValue.TwinRunner, secrets)
	}

	// 关闭 runner 并清除 secret。
	runtimeValue.TwinRunner.Enabled = false
	runtimeValue.TwinRunner.Secret = ""
	clearResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/runtime",
		map[string]any{
			"value":         runtimeValue,
			"clear_secrets": []string{"twin_runner.secret"},
			"note":          "clear twin runner secret",
		},
		fixture.authKey,
		ifMatch,
	)
	clearedRevision := revisionFromPut(t, clearResp)
	cleared, err := fixture.service.Load(t.Context(), clearedRevision)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.TwinRunner.Secret != "" {
		t.Fatalf("cleared twin runner secret = %q", cleared.TwinRunner.Secret)
	}
	runtimeValue, secrets, _ = getRuntimeModule()
	if containsString(secrets, "twin_runner.secret") || runtimeValue.TwinRunner.Secret != "" {
		t.Fatalf("configured secrets after clear = %#v, twin_runner = %+v", secrets, runtimeValue.TwinRunner)
	}
	if err := fixture.storage.GetDB().First(&runtimeRow, 1).Error; err != nil {
		t.Fatal(err)
	}
	if runtimeRow.TwinRunnerSecretCiphertext != "" {
		t.Fatalf("cleared database secret = %q", runtimeRow.TwinRunnerSecretCiphertext)
	}
}

func assertTwinRunnerFieldError(t *testing.T, resp *http.Response, wantPath string) {
	t.Helper()
	if resp.StatusCode != http.StatusUnprocessableEntity {
		body := readResponseBody(t, resp)
		t.Fatalf("status = %d, want 422; body=%s", resp.StatusCode, body)
	}
	var body errorResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != "config_invalid" ||
		len(body.Error.Fields) != 1 ||
		body.Error.Fields[0].Path != wantPath {
		t.Fatalf("error = %+v, want field %q", body.Error, wantPath)
	}
}

func TestAdminAPIConfigModuleSecretsInheritOverrideClear(t *testing.T) {
	fixture := newModuleAdminFixture(t, 1)
	const updatedSecret = "sk-admin-api-updated"
	ifMatch := fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision))
	providerValue := map[string]any{
		"provider": "openai",
		"providers": map[string]any{
			"openai": map[string]any{
				"provider":      "openai",
				"api_base_url":  "https://example.test/v1",
				"default_model": "gpt-5",
			},
		},
	}

	inheritedResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/providers",
		map[string]any{"value": providerValue, "note": "inherit secret"},
		fixture.authKey,
		ifMatch,
	)
	inheritedRevision := revisionFromPut(t, inheritedResp)
	ifMatch = fmt.Sprintf("%q", fmt.Sprint(inheritedRevision))
	inherited, err := fixture.service.Load(t.Context(), inheritedRevision)
	if err != nil {
		t.Fatal(err)
	}
	if inherited.Providers["openai"].APIKey != testProviderSecret {
		t.Fatalf("inherited API key = %q", inherited.Providers["openai"].APIKey)
	}

	overrideResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/providers",
		map[string]any{
			"value": providerValue,
			"secrets": map[string]string{
				"providers.openai.api_key": updatedSecret,
			},
			"note": "override secret",
		},
		fixture.authKey,
		ifMatch,
	)
	overrideRevision := revisionFromPut(t, overrideResp)
	ifMatch = fmt.Sprintf("%q", fmt.Sprint(overrideRevision))
	overridden, err := fixture.service.Load(t.Context(), overrideRevision)
	if err != nil {
		t.Fatal(err)
	}
	if overridden.Providers["openai"].APIKey != updatedSecret {
		t.Fatalf("overridden API key = %q", overridden.Providers["openai"].APIKey)
	}

	redactedResp := doSignedHandlerRequest(
		t,
		fixture.handler,
		http.MethodGet,
		"/admin/v1/config/providers",
		nil,
		fixture.authKey,
		"",
	)
	raw := readResponseBody(t, redactedResp)
	if strings.Contains(raw, testProviderSecret) || strings.Contains(raw, updatedSecret) {
		t.Fatalf("GET providers leaked plaintext secret: %s", raw)
	}
	if !strings.Contains(raw, config.RedactedSecret) {
		t.Fatalf("GET providers did not redact API key: %s", raw)
	}

	clearResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/providers",
		map[string]any{
			"value":         providerValue,
			"clear_secrets": []string{"providers.openai.api_key"},
			"note":          "clear secret",
		},
		fixture.authKey,
		ifMatch,
	)
	clearRevision := revisionFromPut(t, clearResp)
	ifMatch = fmt.Sprintf("%q", fmt.Sprint(clearRevision))
	cleared, err := fixture.service.Load(t.Context(), clearRevision)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Providers["openai"].APIKey != "" {
		t.Fatalf("cleared API key = %q", cleared.Providers["openai"].APIKey)
	}

	activeRevision, err := fixture.service.ActiveRevision(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if activeRevision != fixture.activeRevision {
		t.Fatalf("secret updates auto-activated revision %d", activeRevision)
	}
	for _, revisionID := range []uint64{inheritedRevision, overrideRevision, clearRevision} {
		revision, err := fixture.store.GetRevision(t.Context(), revisionID)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(revision.Payload, testProviderSecret) ||
			strings.Contains(revision.Payload, updatedSecret) {
			t.Fatalf("revision %d payload contains plaintext secret", revisionID)
		}
	}

	badSecretResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/providers",
		map[string]any{
			"value":   providerValue,
			"secrets": map[string]string{"providers.openai.default_model": "not-a-secret"},
		},
		fixture.authKey,
		ifMatch,
	)
	assertAdminError(t, badSecretResp, http.StatusUnprocessableEntity, "config_invalid")
}

func TestAdminAPIConfigModuleEndpointsRequireAuth(t *testing.T) {
	fixture := newModuleAdminFixture(t, 1)
	requests := []struct {
		method string
		path   string
		body   []byte
	}{
		{method: http.MethodGet, path: "/admin/v1/config/agents"},
		{method: http.MethodGet, path: "/admin/v1/config/revisions"},
		{method: http.MethodPut, path: "/admin/v1/config/agents", body: []byte(`{"value":{"agent":"main","agents":[]}}`)},
		{
			method: http.MethodPost,
			path:   fmt.Sprintf("/admin/v1/config/revisions/%d/activate", fixture.activeRevision),
		},
	}
	for _, tt := range requests {
		req := httptest.NewRequest(tt.method, tt.path, bytes.NewReader(tt.body))
		req.Header.Set("If-Match", fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision)))
		recorder := httptest.NewRecorder()
		fixture.handler.ServeHTTP(recorder, req)
		assertAdminError(t, recorder.Result(), http.StatusUnauthorized, "admin_auth_failed")
	}
}

func TestAdminAPIConfigModuleRejectsInvalidFullRuntime(t *testing.T) {
	fixture := newModuleAdminFixture(t, 1)
	revisions, err := fixture.service.ListRevisions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	resp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/agents",
		map[string]any{
			"value": map[string]any{
				"agent": "main",
				"agents": []any{map[string]any{
					"name":     "main",
					"provider": "missing",
				}},
			},
		},
		fixture.authKey,
		fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision)),
	)
	assertAdminError(t, resp, http.StatusUnprocessableEntity, "config_invalid")
	revisionsAfter, err := fixture.service.ListRevisions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(revisionsAfter) != len(revisions) {
		t.Fatalf("invalid module update created a revision: before=%d after=%d", len(revisions), len(revisionsAfter))
	}
}

func TestAdminAPIConfigModulesRoundTripAllModules(t *testing.T) {
	fixture := newModuleAdminFixture(t, 1)
	ifMatch := fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision))
	for _, moduleName := range []string{
		config.ModuleAgents,
		config.ModuleProviders,
		config.ModuleMCP,
		config.ModuleChannels,
		config.ModuleRuntime,
		config.ModuleMappings,
	} {
		t.Run(moduleName, func(t *testing.T) {
			getResp := doSignedHandlerRequest(
				t,
				fixture.handler,
				http.MethodGet,
				"/admin/v1/config/"+moduleName,
				nil,
				fixture.authKey,
				"",
			)
			if getResp.StatusCode != http.StatusOK {
				body := readResponseBody(t, getResp)
				t.Fatalf("GET status = %d, body = %s", getResp.StatusCode, body)
			}
			var getBody struct {
				Data struct {
					Value json.RawMessage `json:"value"`
				} `json:"data"`
			}
			decodeResponse(t, getResp, &getBody)
			putResp := doSignedJSONRequest(
				t,
				fixture.handler,
				http.MethodPut,
				"/admin/v1/config/"+moduleName,
				map[string]any{"value": json.RawMessage(getBody.Data.Value)},
				fixture.authKey,
				ifMatch,
			)
			candidateID := revisionFromPut(t, putResp)
			ifMatch = fmt.Sprintf("%q", fmt.Sprint(candidateID))
			candidate, err := fixture.service.Load(t.Context(), candidateID)
			if err != nil {
				t.Fatal(err)
			}
			if candidate.Providers["openai"].APIKey != testProviderSecret {
				t.Fatalf("module %s did not inherit provider secret", moduleName)
			}
			if candidate.TwinRunner == nil ||
				candidate.TwinRunner.Secret != "twin-runner-fixture-secret" {
				t.Fatalf("module %s did not inherit twin runner secret: %+v", moduleName, candidate.TwinRunner)
			}
		})
	}
}

func TestAdminAPIActivationAppliesHotConfigAndAdvancesRunningRevision(t *testing.T) {
	fixture := newModuleAdminFixture(t, 1)
	runtime := moduleAdminRuntime(fixture.workspace)
	value, err := json.Marshal(config.ChannelsModule{Channels: runtime.Channels})
	if err != nil {
		t.Fatal(err)
	}
	candidate, _, err := fixture.service.UpdateModule(
		t.Context(),
		config.ModuleChannels,
		fixture.activeRevision,
		config.ModuleUpdate{Value: value, Note: "hot change"},
	)
	if err != nil {
		t.Fatal(err)
	}
	applier := &fakeHotApplier{result: HotApplyResult{
		Applied:         true,
		RunningRevision: candidate,
		PendingRestart:  false,
	}}
	fixture.admin.SetHotApplier(applier)

	activateResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPost,
		fmt.Sprintf("/admin/v1/config/revisions/%d/activate", candidate),
		map[string]any{"note": "activate hot change"},
		fixture.authKey,
		fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision)),
	)
	if activateResp.StatusCode != http.StatusOK {
		t.Fatalf("activate status = %d", activateResp.StatusCode)
	}
	var activateResult struct {
		Data struct {
			ActiveRevision  uint64 `json:"activeRevision"`
			RunningRevision uint64 `json:"runningRevision"`
			PendingRestart  bool   `json:"pendingRestart"`
			HotApplied      bool   `json:"hotApplied"`
			ApplyMode       string `json:"applyMode"`
		} `json:"data"`
	}
	decodeResponse(t, activateResp, &activateResult)
	if applier.gotRevision != candidate ||
		activateResult.Data.ActiveRevision != candidate ||
		activateResult.Data.RunningRevision != candidate ||
		activateResult.Data.PendingRestart ||
		!activateResult.Data.HotApplied ||
		activateResult.Data.ApplyMode != "hot" {
		t.Fatalf("activate data = %#v, applier revision = %d", activateResult.Data, applier.gotRevision)
	}
	if got := fixture.admin.RunningRevision(); got != candidate {
		t.Fatalf("admin RunningRevision() = %d, want %d", got, candidate)
	}
}

func TestChannelDigitalTwinUpdateKeepsRestartDigestStable(t *testing.T) {
	fixture := newModuleAdminFixture(t, 1, func(runtime *config.RuntimeConfig) {
		runtime.Channels = &config.ChannelsConfig{
			WxCom: &config.WxComChannelConfig{
				Enabled: true,
				Accounts: map[string]config.WxComAccountConfig{
					"work": {
						Enabled:      true,
						BotID:        "bot-1",
						Secret:       "wx-secret",
						DefaultAgent: "main",
					},
				},
			},
		}
	})
	getResp := doSignedHandlerRequest(
		t,
		fixture.handler,
		http.MethodGet,
		"/admin/v1/config/channels",
		nil,
		fixture.authKey,
		"",
	)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET channels status = %d", getResp.StatusCode)
	}
	var getBody struct {
		Data struct {
			Value json.RawMessage `json:"value"`
		} `json:"data"`
	}
	decodeResponse(t, getResp, &getBody)
	var channels config.ChannelsModule
	if err := json.Unmarshal(getBody.Data.Value, &channels); err != nil {
		t.Fatal(err)
	}
	account := channels.Channels.WxCom.Accounts["work"]
	account.DigitalTwin = &config.DigitalTwinConfig{
		Enabled:         true,
		Mode:            config.DigitalTwinModeAction,
		PrivateChatOnly: new(bool),
		UserMap:         map[string]string{"wx-1": "Emp002"},
	}
	channels.Channels.WxCom.Accounts["work"] = account
	value, err := json.Marshal(channels)
	if err != nil {
		t.Fatal(err)
	}
	putResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/channels",
		map[string]any{"value": json.RawMessage(value), "note": "digital twin"},
		fixture.authKey,
		fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision)),
	)
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT channels status = %d", putResp.StatusCode)
	}
	var putResult struct {
		Data struct {
			Revision uint64 `json:"revision"`
		} `json:"data"`
	}
	decodeResponse(t, putResp, &putResult)
	activeRuntime, err := fixture.service.Load(t.Context(), fixture.activeRevision)
	if err != nil {
		t.Fatal(err)
	}
	candidateRuntime, err := fixture.service.Load(t.Context(), putResult.Data.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if got := candidateRuntime.Channels.WxCom.Accounts["work"].DigitalTwin; got == nil ||
		got.Mode != config.DigitalTwinModeAction {
		t.Fatalf("digital twin mode was not persisted: %+v", got)
	}
	activeDigest, err := fixture.service.RestartOnlyDigest(activeRuntime)
	if err != nil {
		t.Fatal(err)
	}
	candidateDigest, err := fixture.service.RestartOnlyDigest(candidateRuntime)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(activeDigest, candidateDigest) {
		t.Fatalf("digital twin update changed restart digest\nactive=%s\ncandidate=%s", activeDigest, candidateDigest)
	}
}

func TestRuntimeDelegationUpdateWithDefaultsKeepsRestartDigestStable(t *testing.T) {
	fixture := newModuleAdminFixture(t, 1)
	getResp := doSignedHandlerRequest(
		t,
		fixture.handler,
		http.MethodGet,
		"/admin/v1/config/runtime",
		nil,
		fixture.authKey,
		"",
	)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET runtime status = %d", getResp.StatusCode)
	}
	var getBody struct {
		Data struct {
			Value json.RawMessage `json:"value"`
		} `json:"data"`
	}
	decodeResponse(t, getResp, &getBody)
	var runtime config.RuntimeModule
	if err := json.Unmarshal(getBody.Data.Value, &runtime); err != nil {
		t.Fatal(err)
	}
	if runtime.WebSocket == nil {
		runtime.WebSocket = &config.WebSocketConfig{}
	}
	runtime.WebSocket.SetDefaults()
	if runtime.MCPServer == nil {
		runtime.MCPServer = &config.MCPServerConfig{}
	}
	runtime.MCPServer.SetDefaults()
	if runtime.Delegation == nil {
		runtime.Delegation = &config.DelegationConfig{}
	}
	runtime.Delegation.Enabled = true
	value, err := json.Marshal(runtime)
	if err != nil {
		t.Fatal(err)
	}
	putResp := doSignedJSONRequest(
		t,
		fixture.handler,
		http.MethodPut,
		"/admin/v1/config/runtime",
		map[string]any{"value": json.RawMessage(value), "note": "delegation"},
		fixture.authKey,
		fmt.Sprintf("%q", fmt.Sprint(fixture.activeRevision)),
	)
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT runtime status = %d", putResp.StatusCode)
	}
	var putResult struct {
		Data struct {
			Revision uint64 `json:"revision"`
		} `json:"data"`
	}
	decodeResponse(t, putResp, &putResult)
	activeRuntime, err := fixture.service.Load(t.Context(), fixture.activeRevision)
	if err != nil {
		t.Fatal(err)
	}
	candidateRuntime, err := fixture.service.Load(t.Context(), putResult.Data.Revision)
	if err != nil {
		t.Fatal(err)
	}
	activeDigest, err := fixture.service.RestartOnlyDigest(activeRuntime)
	if err != nil {
		t.Fatal(err)
	}
	candidateDigest, err := fixture.service.RestartOnlyDigest(candidateRuntime)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(activeDigest, candidateDigest) {
		t.Fatalf("delegation update changed restart digest\nactive=%s\ncandidate=%s", activeDigest, candidateDigest)
	}
}

func newModuleAdminFixture(
	t *testing.T,
	runningRevision uint64,
	mutate ...func(*config.RuntimeConfig),
) moduleAdminFixture {
	t.Helper()
	workspace := t.TempDir()
	rootKey := bytes.Repeat([]byte{0x35}, 32)
	authKey, err := config.DeriveAdminAuthKey(rootKey)
	if err != nil {
		t.Fatal(err)
	}
	storage, err := db.NewSQLiteStorage(filepath.Join(workspace, "admin.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := db.NewData(storage)
	t.Cleanup(data.Close)
	service, err := config.NewService(data.Config(), rootKey, workspace)
	if err != nil {
		t.Fatal(err)
	}
	runtime := moduleAdminRuntime(workspace)
	for _, apply := range mutate {
		apply(runtime)
	}
	revisionID, err := service.Import(t.Context(), runtime, "module API test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Activate(t.Context(), revisionID, "module API test"); err != nil {
		t.Fatal(err)
	}
	admin, err := New(Options{
		AuthKey:         authKey,
		Config:          service,
		RunningRevision: runningRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	return moduleAdminFixture{
		handler:        admin.Handler(),
		admin:          admin,
		service:        service,
		store:          data.Config(),
		storage:        storage,
		authKey:        authKey,
		activeRevision: revisionID,
		workspace:      workspace,
	}
}

func moduleAdminRuntime(workspace string) *config.RuntimeConfig {
	return &config.RuntimeConfig{
		ManagerConfig: config.ManagerConfig{
			Workspace: workspace,
			Provider:  "openai",
			Providers: map[string]*config.ProviderConfig{
				"openai": {
					Provider:     "openai",
					APIKey:       testProviderSecret,
					DefaultModel: "gpt-5",
				},
			},
			Agents: []*config.AgentConfig{{
				Name:         "main",
				ProviderName: "openai",
				Mcp:          []string{"tools"},
			}},
			MCP: []*config.MCPConfig{{
				Name:    "tools",
				Enabled: true,
				Command: "tools-server",
			}},
		},
		WebSocket: &config.WebSocketConfig{
			Enabled:      true,
			DefaultAgent: "main",
		},
		TwinRunner: &config.TwinRunnerConfig{
			Enabled:               true,
			BaseURL:               "http://127.0.0.1:8770",
			Secret:                "twin-runner-fixture-secret",
			ReadyTimeoutSeconds:   10,
			IdleCloseMinutes:      10,
			RequestTimeoutSeconds: 15,
		},
	}
}

func doSignedJSONRequest(
	t *testing.T,
	handler http.Handler,
	method string,
	path string,
	body any,
	key []byte,
	ifMatch string,
) *http.Response {
	t.Helper()
	var payload []byte
	var err error
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(payload))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	signTestRequest(t, req, key, time.Now())
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder.Result()
}

func doSignedHandlerRequest(
	t *testing.T,
	handler http.Handler,
	method string,
	path string,
	body []byte,
	key []byte,
	ifMatch string,
) *http.Response {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	signTestRequest(t, req, key, time.Now())
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder.Result()
}

func revisionFromPut(t *testing.T, resp *http.Response) uint64 {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		body := readResponseBody(t, resp)
		t.Fatalf("PUT status = %d, body = %s", resp.StatusCode, body)
	}
	var result struct {
		Data struct {
			Revision uint64 `json:"revision"`
		} `json:"data"`
	}
	decodeResponse(t, resp, &result)
	if result.Data.Revision == 0 {
		t.Fatal("PUT returned revision 0")
	}
	return result.Data.Revision
}

func decodeResponse(t *testing.T, resp *http.Response, target any) {
	t.Helper()
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
		t.Fatal(err)
	}
}

func readResponseBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	var buffer bytes.Buffer
	if _, err := buffer.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
