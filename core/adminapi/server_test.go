package adminapi

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

const testProviderSecret = "sk-admin-api-secret"

func TestAdminAPIConfigAndRuntimeStatus(t *testing.T) {
	admin, key, revisionID := newAdminTestServer(t, 1)
	client := admin.Client()

	req, err := http.NewRequest(http.MethodGet, admin.URL+"/admin/v1/config", nil)
	if err != nil {
		t.Fatal(err)
	}
	signTestRequest(t, req, key, time.Now())
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET config status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("ETag"); got != fmt.Sprintf("%q", fmt.Sprint(revisionID)) {
		t.Fatalf("ETag = %q", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("unexpected CORS header %q", got)
	}
	if len(resp.Cookies()) != 0 {
		t.Fatalf("unexpected cookies: %#v", resp.Cookies())
	}
	var configBody struct {
		Data config.RuntimeConfig `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&configBody); err != nil {
		t.Fatal(err)
	}
	if configBody.Data.Providers["openai"].APIKey != config.RedactedSecret {
		t.Fatalf("provider secret was not redacted: %#v", configBody.Data.Providers["openai"])
	}
	encoded, _ := json.Marshal(configBody)
	if strings.Contains(string(encoded), testProviderSecret) {
		t.Fatalf("config response leaked secret: %s", encoded)
	}

	runtimeResp := doSignedRequest(t, client, http.MethodGet, admin.URL+"/admin/v1/runtime/config", nil, key, time.Now())
	defer runtimeResp.Body.Close()
	if runtimeResp.StatusCode != http.StatusOK {
		t.Fatalf("GET runtime config status = %d", runtimeResp.StatusCode)
	}
	var runtimeBody struct {
		Data struct {
			ActiveRevision  uint64 `json:"activeRevision"`
			RunningRevision uint64 `json:"runningRevision"`
			PendingRestart  bool   `json:"pendingRestart"`
		} `json:"data"`
	}
	if err := json.NewDecoder(runtimeResp.Body).Decode(&runtimeBody); err != nil {
		t.Fatal(err)
	}
	if runtimeBody.Data.ActiveRevision != revisionID ||
		runtimeBody.Data.RunningRevision != 1 ||
		runtimeBody.Data.PendingRestart {
		t.Fatalf("runtime status = %#v", runtimeBody.Data)
	}

	loginResp := doSignedRequest(t, client, http.MethodGet, admin.URL+"/admin/v1/login", nil, key, time.Now())
	defer loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusNotFound {
		t.Fatalf("login route status = %d, want 404", loginResp.StatusCode)
	}
	if len(loginResp.Cookies()) != 0 {
		t.Fatalf("login route set cookies: %#v", loginResp.Cookies())
	}
}

func TestAdminAPIRuntimeReportsPendingRestart(t *testing.T) {
	admin, key, revisionID := newAdminTestServer(t, 0)
	resp := doSignedRequest(t, admin.Client(), http.MethodGet, admin.URL+"/admin/v1/runtime/config", nil, key, time.Now())
	defer resp.Body.Close()
	var body struct {
		Data struct {
			ActiveRevision  uint64 `json:"activeRevision"`
			RunningRevision uint64 `json:"runningRevision"`
			PendingRestart  bool   `json:"pendingRestart"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Data.ActiveRevision != revisionID || body.Data.RunningRevision != 0 || !body.Data.PendingRestart {
		t.Fatalf("runtime status = %#v", body.Data)
	}
}

func TestAdminAPIRejectsInvalidAuthentication(t *testing.T) {
	admin, key, _ := newAdminTestServer(t, 1)
	client := admin.Client()
	wrongKey := bytes.Repeat([]byte{0x44}, 32)

	tests := []struct {
		name    string
		request func(t *testing.T) *http.Request
	}{
		{
			name: "missing headers",
			request: func(t *testing.T) *http.Request {
				req, _ := http.NewRequest(http.MethodGet, admin.URL+"/admin/v1/config", nil)
				return req
			},
		},
		{
			name: "wrong key",
			request: func(t *testing.T) *http.Request {
				req, _ := http.NewRequest(http.MethodGet, admin.URL+"/admin/v1/config", nil)
				signTestRequest(t, req, wrongKey, time.Now())
				return req
			},
		},
		{
			name: "expired timestamp",
			request: func(t *testing.T) *http.Request {
				req, _ := http.NewRequest(http.MethodGet, admin.URL+"/admin/v1/config", nil)
				signTestRequest(t, req, key, time.Now().Add(-61*time.Second))
				return req
			},
		},
		{
			name: "path mismatch",
			request: func(t *testing.T) *http.Request {
				req, _ := http.NewRequest(http.MethodGet, admin.URL+"/admin/v1/config", nil)
				signTestRequest(t, req, key, time.Now())
				req.URL.Path = "/admin/v1/runtime/config"
				return req
			},
		},
		{
			name: "query mismatch",
			request: func(t *testing.T) *http.Request {
				req, _ := http.NewRequest(http.MethodGet, admin.URL+"/admin/v1/config?scope=one", nil)
				signTestRequest(t, req, key, time.Now())
				req.URL.RawQuery = "scope=two"
				return req
			},
		},
		{
			name: "body mismatch",
			request: func(t *testing.T) *http.Request {
				req, _ := http.NewRequest(http.MethodPost, admin.URL+"/admin/v1/config", strings.NewReader("one"))
				signTestRequest(t, req, key, time.Now())
				req.Body = io.NopCloser(strings.NewReader("two"))
				return req
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := client.Do(tt.request(t))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			assertAdminError(t, resp, http.StatusUnauthorized, "admin_auth_failed")
		})
	}
}

func TestAdminAPIRejectsReplayedNonce(t *testing.T) {
	admin, key, _ := newAdminTestServer(t, 1)
	client := admin.Client()
	first, _ := http.NewRequest(http.MethodGet, admin.URL+"/admin/v1/config", nil)
	signTestRequest(t, first, key, time.Now())
	second := first.Clone(context.Background())

	firstResp, err := client.Do(first)
	if err != nil {
		t.Fatal(err)
	}
	defer firstResp.Body.Close()
	if firstResp.StatusCode != http.StatusOK {
		t.Fatalf("first status = %d", firstResp.StatusCode)
	}
	secondResp, err := client.Do(second)
	if err != nil {
		t.Fatal(err)
	}
	defer secondResp.Body.Close()
	assertAdminError(t, secondResp, http.StatusUnauthorized, "admin_auth_replayed")
}

func TestAdminServerBindsIndependentListener(t *testing.T) {
	workspace := t.TempDir()
	rootKey := bytes.Repeat([]byte{0x19}, 32)
	authKey, err := config.DeriveAdminAuthKey(rootKey)
	if err != nil {
		t.Fatal(err)
	}
	service, cleanup := newAdminTestService(t, workspace, rootKey)
	defer cleanup()

	server, err := New(Options{
		Address:         "127.0.0.1:0",
		AuthKey:         authKey,
		Config:          service,
		RunningRevision: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := server.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if server.Address() == "" || server.Address() == "127.0.0.1:0" {
		t.Fatalf("listener address = %q", server.Address())
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), time.Second)
	defer shutdownCancel()
	if err := server.Stop(shutdownCtx); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
}

func newAdminTestServer(t *testing.T, runningRevision uint64) (*httptest.Server, []byte, uint64) {
	t.Helper()
	workspace := t.TempDir()
	rootKey := bytes.Repeat([]byte{0x23}, 32)
	authKey, err := config.DeriveAdminAuthKey(rootKey)
	if err != nil {
		t.Fatal(err)
	}
	service, cleanup := newAdminTestService(t, workspace, rootKey)
	t.Cleanup(cleanup)
	revisionID, err := service.Import(t.Context(), testAdminRuntime(workspace), "admin API test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Activate(t.Context(), revisionID, "admin API test"); err != nil {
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
	httpServer := httptest.NewServer(admin.Handler())
	t.Cleanup(httpServer.Close)
	return httpServer, authKey, revisionID
}

func newAdminTestService(t *testing.T, workspace string, key []byte) (*config.Service, func()) {
	t.Helper()
	storage, err := db.NewSQLiteStorage(filepath.Join(workspace, "admin.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := db.NewData(storage)
	service, err := config.NewService(data.Config(), key, workspace)
	if err != nil {
		data.Close()
		t.Fatal(err)
	}
	return service, data.Close
}

func testAdminRuntime(workspace string) *config.RuntimeConfig {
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
			}},
		},
	}
}

func signTestRequest(t *testing.T, req *http.Request, key []byte, at time.Time) {
	t.Helper()
	body, err := readRequestBody(req)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	nonceText := base64.StdEncoding.EncodeToString(nonce)
	timestamp := at.Unix()
	req.Header.Set(HeaderTimestamp, fmt.Sprint(timestamp))
	req.Header.Set(HeaderNonce, nonceText)

	bodySum := sha256.Sum256(body)
	claim := authClaim{
		Version:    authVersion,
		Timestamp:  timestamp,
		Nonce:      nonceText,
		Method:     req.Method,
		Path:       req.URL.Path,
		Query:      req.URL.RawQuery,
		BodySHA256: hex.EncodeToString(bodySum[:]),
	}
	plaintext, err := json.Marshal(claim)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	proof := gcm.Seal(nil, nonce, plaintext, nil)
	req.Header.Set(HeaderProof, base64.StdEncoding.EncodeToString(proof))
}

func doSignedRequest(
	t *testing.T,
	client *http.Client,
	method string,
	url string,
	body io.Reader,
	key []byte,
	at time.Time,
) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	signTestRequest(t, req, key, at)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func assertAdminError(t *testing.T, resp *http.Response, status int, code string) {
	t.Helper()
	if resp.StatusCode != status {
		t.Fatalf("status = %d, want %d", resp.StatusCode, status)
	}
	var body errorResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != code {
		t.Fatalf("error code = %q, want %q", body.Error.Code, code)
	}
}
