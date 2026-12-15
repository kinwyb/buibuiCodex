package api

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientSignsRequestsAndLoadsOverview(t *testing.T) {
	key := bytes.Repeat([]byte{0x2a}, 32)
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := verifySignedRequest(r, key); err != nil {
			t.Errorf("request %s: %v", r.URL.Path, err)
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/prefix/admin/v1/runtime/config":
			io.WriteString(w, `{"data":{"activeRevision":12,"runningRevision":11,"pendingRestart":true}}`)
		case "/prefix/admin/v1/config":
			io.WriteString(w, `{"data":{
				"agents":[{"name":"main"},{"name":"review"}],
				"providers":{"openai":{},"anthropic":{}},
				"mcp":[{"name":"tools"},{"name":"search"},{"name":"memory"}],
				"channels":{
					"telegram":{"enabled":true},
					"whatsapp":{"enabled":false},
					"feishu":{"enabled":true},
					"cli":{"enabled":false},
					"wxcom":{"enabled":true,"accounts":{}}
				}
			}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := New(server.URL+"/prefix", key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.LoadOverview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !got.RuntimeLoaded || !got.ConfigLoaded {
		t.Fatalf("loaded flags = %+v", got)
	}
	if got.ActiveRevision != 12 || got.RunningRevision != 11 || !got.PendingRestart {
		t.Fatalf("runtime = %+v", got)
	}
	if got.AgentCount != 2 || got.ProviderCount != 2 || got.MCPCount != 3 || got.EnabledChannelCount != 3 {
		t.Fatalf("counts = %+v", got)
	}
	if len(paths) != 2 ||
		paths[0] != "/prefix/admin/v1/runtime/config" ||
		paths[1] != "/prefix/admin/v1/config" {
		t.Fatalf("paths = %q", paths)
	}
}

func TestClientReturnsStructuredAPIError(t *testing.T) {
	key := bytes.Repeat([]byte{0x31}, 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := verifySignedRequest(r, key); err != nil {
			t.Errorf("request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"code":"admin_auth_failed","message":"管理认证失败"}}`)
	}))
	defer server.Close()

	client, err := New(server.URL, key)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.LoadOverview(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want APIError", err)
	}
	if apiErr.Status != http.StatusUnauthorized || apiErr.Code != "admin_auth_failed" {
		t.Fatalf("API error = %+v", apiErr)
	}
}

func TestClientSavesAndActivatesAgents(t *testing.T) {
	key := bytes.Repeat([]byte{0x52}, 32)
	var sawSave, sawActivate bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := verifySignedRequest(r, key); err != nil {
			t.Errorf("request %s: %v", r.URL.Path, err)
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/admin/v1/config/agents":
			sawSave = true
			if got := r.Header.Get("If-Match"); got != `"12"` {
				t.Errorf("If-Match = %q", got)
			}
			var body struct {
				Value AgentsValue `json:"value"`
				Note  string      `json:"note"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode save body: %v", err)
			}
			if body.Value.Agent != "main" || len(body.Value.Agents) != 1 ||
				body.Value.Agents[0].Model != "gpt-5-mini" ||
				body.Value.Agents[0].MCPProvider["tools"] == nil ||
				body.Note != "change model" {
				t.Errorf("save body = %#v", body)
			}
			io.WriteString(w, `{"data":{"revision":13,"activeRevision":12,"runningRevision":11,"pendingRestart":true}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/admin/v1/config/revisions/13/activate":
			sawActivate = true
			if got := r.Header.Get("If-Match"); got != `"12"` {
				t.Errorf("activate If-Match = %q", got)
			}
			io.WriteString(w, `{"data":{"activeRevision":13,"runningRevision":11,"pendingRestart":true,"applyMode":"restart"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := New(server.URL, key)
	if err != nil {
		t.Fatal(err)
	}
	save, err := client.SaveAgents(context.Background(), AgentsValue{
		Agent: "main",
		Agents: []Agent{{
			Name:        "main",
			Provider:    "openai",
			Model:       "gpt-5-mini",
			MCPProvider: map[string]json.RawMessage{"tools": json.RawMessage(`{"auth":"***"}`)},
		}},
	}, 12, "change model")
	if err != nil {
		t.Fatal(err)
	}
	if save.Revision != 13 || save.ActiveRevision != 12 || !save.PendingRestart {
		t.Fatalf("save result = %+v", save)
	}
	activate, err := client.ActivateRevision(context.Background(), 13, 12, "activate")
	if err != nil {
		t.Fatal(err)
	}
	if activate.ActiveRevision != 13 || activate.RunningRevision != 11 || activate.ApplyMode != "restart" {
		t.Fatalf("activate result = %+v", activate)
	}
	if !sawSave || !sawActivate {
		t.Fatalf("requests seen: save=%v activate=%v", sawSave, sawActivate)
	}
}

func TestClientPreservesConfigValidationFields(t *testing.T) {
	key := bytes.Repeat([]byte{0x53}, 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		io.WriteString(w, `{"error":{"code":"config_invalid","message":"配置校验失败","fields":[{"path":"agents[0].provider","message":"provider is not defined"}]}}`)
	}))
	defer server.Close()

	client, err := New(server.URL, key)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.SaveAgents(context.Background(), AgentsValue{}, 12, "")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want APIError", err)
	}
	if apiErr.Status != http.StatusUnprocessableEntity || apiErr.Code != "config_invalid" ||
		len(apiErr.Fields) != 1 || apiErr.Fields[0].Path != "agents[0].provider" {
		t.Fatalf("API error = %+v", apiErr)
	}
}

func TestClientLoadAgentsFiltersDisabledMCP(t *testing.T) {
	key := bytes.Repeat([]byte{0x54}, 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := verifySignedRequest(r, key); err != nil {
			t.Errorf("request %s: %v", r.URL.Path, err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/admin/v1/config/agents":
			io.WriteString(w, `{"data":{
				"module":"agents",
				"value":{"agent":"main","agents":[{"name":"main","provider":"openai","model":"gpt-5"}]},
				"activeRevision":12,
				"runningRevision":12
			}}`)
		case "/admin/v1/config":
			io.WriteString(w, `{"data":{
				"providers":{"openai":{},"anthropic":{}},
				"mcp":[
					{"name":"tools","enabled":true},
					{"name":"disabled","enabled":false}
				]
			}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := New(server.URL, key)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := client.LoadAgents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Providers) != 2 || snapshot.Providers[0] != "anthropic" || snapshot.Providers[1] != "openai" {
		t.Fatalf("providers = %q", snapshot.Providers)
	}
	if len(snapshot.MCP) != 1 || snapshot.MCP[0] != "tools" {
		t.Fatalf("MCP options = %q", snapshot.MCP)
	}
}

func TestClientLoadsRevisionHistory(t *testing.T) {
	key := bytes.Repeat([]byte{0x58}, 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := verifySignedRequest(r, key); err != nil {
			t.Errorf("request %s: %v", r.URL.Path, err)
		}
		if r.Method != http.MethodGet || r.URL.Path != "/admin/v1/config/revisions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"data":{
			"revisions":[
				{"revision":13,"createdAt":"2026-11-30T06:00:00Z","note":"candidate","createdBy":"admin-key","active":false,"running":false},
				{"revision":12,"createdAt":"2026-11-30T05:00:00Z","note":"rollback target","createdBy":"admin-key","active":true,"running":true}
			],
			"activeRevision":12,
			"runningRevision":11,
			"pendingRestart":true
		}}`)
	}))
	defer server.Close()

	client, err := New(server.URL, key)
	if err != nil {
		t.Fatal(err)
	}
	history, err := client.LoadRevisions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Revisions) != 2 ||
		history.Revisions[1].Revision != 12 ||
		history.Revisions[1].Note != "rollback target" ||
		!history.Revisions[1].Active ||
		history.Revisions[0].CreatedAt.IsZero() ||
		history.ActiveRevision != 12 ||
		history.RunningRevision != 11 ||
		!history.PendingRestart {
		t.Fatalf("history = %+v", history)
	}
}

func TestClientSavesModuleSecretMutations(t *testing.T) {
	key := bytes.Repeat([]byte{0x55}, 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := verifySignedRequest(r, key); err != nil {
			t.Errorf("request %s: %v", r.URL.Path, err)
		}
		if got := r.Header.Get("If-Match"); got != `"8"` {
			t.Errorf("If-Match = %q", got)
		}
		var body struct {
			Value        ProvidersValue    `json:"value"`
			Secrets      map[string]string `json:"secrets"`
			ClearSecrets []string          `json:"clear_secrets"`
			Note         string            `json:"note"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body.Value.Provider != "openai" ||
			body.Value.Providers["openai"].DefaultModel != "gpt-5" ||
			body.Secrets["providers.openai.api_key"] != "sk-new" ||
			len(body.ClearSecrets) != 1 ||
			body.ClearSecrets[0] != "providers.anthropic.api_key" ||
			body.Note != "rotate provider secrets" {
			t.Errorf("save body = %#v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"data":{"revision":9,"activeRevision":8,"runningRevision":8,"pendingRestart":false}}`)
	}))
	defer server.Close()

	client, err := New(server.URL, key)
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.SaveModule(context.Background(), "providers", ProvidersValue{
		Provider: "openai",
		Providers: map[string]Provider{
			"openai": {Provider: "openai", DefaultModel: "gpt-5"},
		},
	}, map[string]string{
		"providers.openai.api_key": "sk-new",
	}, []string{
		"providers.anthropic.api_key",
	}, 8, "rotate provider secrets")
	if err != nil {
		t.Fatal(err)
	}
	if result.Revision != 9 {
		t.Fatalf("result = %+v", result)
	}
}

func TestClientLoadsProviderAndMCPModules(t *testing.T) {
	key := bytes.Repeat([]byte{0x56}, 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := verifySignedRequest(r, key); err != nil {
			t.Errorf("request %s: %v", r.URL.Path, err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/admin/v1/config/providers":
			io.WriteString(w, `{"data":{
				"value":{
					"provider":"openai",
					"providers":{
						"openai":{"provider":"openai","api_base_url":"https://api.openai.com/v1","default_model":"gpt-5"}
					}
				},
				"configuredSecrets":["providers.openai.api_key"],
				"activeRevision":7,
				"runningRevision":6,
				"pendingRestart":true
			}}`)
		case "/admin/v1/config/mcp":
			io.WriteString(w, `{"data":{
				"value":{"mcp":[
					{"name":"tools","enabled":true,"command":"npx","args":["-y","tools"],"env":{"TOKEN":"[REDACTED]"},"auth":"[REDACTED]"},
					{"name":"web","enabled":true,"url":"https://mcp.example.com"}
				]},
				"configuredSecrets":["mcp.tools.auth","mcp.tools.env.TOKEN"],
				"activeRevision":7,
				"runningRevision":6,
				"pendingRestart":true
			}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := New(server.URL, key)
	if err != nil {
		t.Fatal(err)
	}
	providers, err := client.LoadProviders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if providers.Value.Provider != "openai" ||
		providers.Value.Providers["openai"].DefaultModel != "gpt-5" ||
		len(providers.ConfiguredSecrets) != 1 {
		t.Fatalf("providers = %+v", providers)
	}
	mcp, err := client.LoadMCP(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(mcp.Value.MCP) != 2 ||
		mcp.Value.MCP[0].Command != "npx" ||
		mcp.Value.MCP[1].URL != "https://mcp.example.com" ||
		len(mcp.ConfiguredSecrets) != 2 {
		t.Fatalf("MCP = %+v", mcp)
	}
}

func TestClientLoadsChannelsAndRuntimeModules(t *testing.T) {
	key := bytes.Repeat([]byte{0x57}, 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := verifySignedRequest(r, key); err != nil {
			t.Errorf("request %s: %v", r.URL.Path, err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/admin/v1/config/channels":
			io.WriteString(w, `{"data":{
				"value":{"channels":{
					"wxcom":{"enabled":true,"accounts":{"main":{"enabled":true,"bot_id":"bot-1","secret":"[REDACTED]","default_agent":"main"}}},
					"telegram":{"enabled":true,"token":"[REDACTED]"},
					"thread_bindings":[{"session_key":"telegram:chat-1","target_channel":"telegram","target_agent":"main","priority":3}]
				}},
				"configuredSecrets":["channels.wxcom.accounts.main.secret","channels.telegram.token"],
				"activeRevision":21,
				"runningRevision":20,
				"pendingRestart":true
			}}`)
		case "/admin/v1/config/runtime":
			io.WriteString(w, `{"data":{
				"value":{
					"websocket":{"enabled":true,"host":"127.0.0.1","port":8765,"page_router":{"enabled":true,"api_key":"[REDACTED]","model":"decision-model-preview","timeout":8,"max_actions":40}},
					"delegation":{"enabled":true},
					"twin_runner":{"enabled":true,"base_url":"http://127.0.0.1:8770","secret":"[REDACTED]","ready_timeout_seconds":10,"idle_close_minutes":10,"request_timeout_seconds":15},
					"mcp_server":{"name":"buibui","port":9090,"baseURL":"http://localhost","clientSecret":"[REDACTED]"},
					"docker_image":"codex:latest"
				},
				"configuredSecrets":["websocket.page_router.api_key","twin_runner.secret","mcp_server.clientSecret"],
				"activeRevision":23,
				"runningRevision":22,
				"pendingRestart":true
			}}`)
		case "/admin/v1/config/mappings":
			io.WriteString(w, `{"data":{
				"value":{"mappings":[
					{"type":"mcp","scope":"mcp_server","source":"ext-1","target":"web-1"},
					{"type":"digital_twin","scope":"main","source":"wx-1","target":"web-2"}
				]},
				"activeRevision":24,
				"runningRevision":23,
				"pendingRestart":true
			}}`)
		case "/admin/v1/config":
			io.WriteString(w, `{"data":{
				"agents":[{"name":"main"},{"name":"review"}],
				"websocket":{"enabled":true,"channel":"ws"},
				"channels":{
					"wxcom":{"enabled":true,"accounts":{"main":{"enabled":true}}},
					"telegram":{"enabled":true}
				}
			}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := New(server.URL, key)
	if err != nil {
		t.Fatal(err)
	}
	channels, err := client.LoadChannels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !channels.Value.Channels.WxCom.Enabled ||
		channels.Value.Channels.WxCom.Accounts["main"].DefaultAgent != "main" ||
		len(channels.Value.Channels.ThreadBindings) != 1 ||
		len(channels.ConfiguredSecrets) != 2 ||
		channels.ActiveRevision != 21 || channels.RunningRevision != 20 ||
		!channels.PendingRestart {
		t.Fatalf("channels = %+v", channels)
	}
	if len(channels.AgentOptions) != 2 ||
		channels.AgentOptions[0] != "main" ||
		channels.AgentOptions[1] != "review" ||
		len(channels.ChannelOptions) != 4 {
		t.Fatalf("channel options = agents %q channels %q",
			channels.AgentOptions, channels.ChannelOptions)
	}

	runtime, err := client.LoadRuntime(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.Value.WebSocket == nil ||
		runtime.Value.WebSocket.Port != 8765 ||
		runtime.Value.WebSocket.PageRouter == nil ||
		runtime.Value.WebSocket.PageRouter.APIKey != "[REDACTED]" ||
		runtime.Value.Delegation == nil ||
		!runtime.Value.Delegation.Enabled ||
		runtime.Value.TwinRunner == nil ||
		!runtime.Value.TwinRunner.Enabled ||
		runtime.Value.TwinRunner.BaseURL != "http://127.0.0.1:8770" ||
		runtime.Value.TwinRunner.Secret != "[REDACTED]" ||
		runtime.Value.TwinRunner.ReadyTimeoutSeconds != 10 ||
		runtime.Value.TwinRunner.IdleCloseMinutes != 10 ||
		runtime.Value.TwinRunner.RequestTimeoutSeconds != 15 ||
		runtime.Value.MCPServer == nil ||
		runtime.Value.MCPServer.Port != 9090 ||
		runtime.Value.DockerImage != "codex:latest" ||
		len(runtime.ConfiguredSecrets) != 3 {
		t.Fatalf("runtime = %+v", runtime)
	}

	mappings, err := client.LoadMappings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(mappings.Value.Mappings) != 2 ||
		mappings.Value.Mappings[1].Scope != "main" ||
		len(mappings.AccountOptions) != 1 ||
		mappings.AccountOptions[0] != "main" {
		t.Fatalf("mappings = %+v", mappings)
	}
}

func TestNewValidatesClientConfig(t *testing.T) {
	key := bytes.Repeat([]byte{0x44}, 32)
	for _, tt := range []struct {
		name    string
		baseURL string
		key     []byte
	}{
		{name: "empty url", baseURL: "", key: key},
		{name: "unsupported scheme", baseURL: "ftp://example.com", key: key},
		{name: "missing host", baseURL: "https://", key: key},
		{name: "wrong key length", baseURL: "https://example.com", key: key[:31]},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := New(tt.baseURL, tt.key); err == nil {
				t.Fatal("New accepted invalid client config")
			}
		})
	}
}

func verifySignedRequest(r *http.Request, key []byte) error {
	timestamp := r.Header.Get(headerTimestamp)
	nonceText := r.Header.Get(headerNonce)
	proofText := r.Header.Get(headerProof)
	if timestamp == "" || nonceText == "" || proofText == "" {
		return errors.New("missing auth headers")
	}
	nonce, err := base64.StdEncoding.DecodeString(nonceText)
	if err != nil {
		return err
	}
	if len(nonce) != 12 {
		return errors.New("nonce is not 12 bytes")
	}
	proof, err := base64.StdEncoding.DecodeString(proofText)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	plaintext, err := gcm.Open(nil, nonce, proof, nil)
	if err != nil {
		return err
	}
	var claim authClaim
	if err := json.Unmarshal(plaintext, &claim); err != nil {
		return err
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	bodySum := sha256.Sum256(body)
	if claim.Version != authVersion ||
		claim.Nonce != nonceText ||
		claim.Method != r.Method ||
		claim.Path != r.URL.Path ||
		claim.Query != r.URL.RawQuery ||
		claim.BodySHA256 != hex.EncodeToString(bodySum[:]) ||
		strings.TrimSpace(timestamp) != jsonInt(claim.Timestamp) {
		return errors.New("claim does not match request")
	}
	return nil
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
