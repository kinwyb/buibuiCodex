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
	bodySum := sha256.Sum256(nil)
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
