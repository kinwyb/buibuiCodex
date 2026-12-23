package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClientLoginSuccess(t *testing.T) {
	var gotBody map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/ws/login" {
			t.Errorf("请求 = %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("解析请求失败: %v", err)
		}
		_ = json.NewEncoder(w).Encode(LoginResult{Token: "tk-1", UserID: "E001", ExpiresAt: 123456})
	}))
	defer server.Close()

	result, err := New(server.URL+"/", 0).Login(context.Background(), "E001", "secret")
	if err != nil {
		t.Fatalf("Login error = %v", err)
	}
	if gotBody["username"] != "E001" || gotBody["password"] != "secret" {
		t.Fatalf("登录请求体 = %+v", gotBody)
	}
	if result.Token != "tk-1" || result.UserID != "E001" || result.ExpiresAt != 123456 {
		t.Fatalf("登录结果 = %+v", result)
	}
}

func TestClientLoginError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"unauthorized","message":"账号或密码错误"}`))
	}))
	defer server.Close()

	_, err := New(server.URL, 0).Login(context.Background(), "E001", "wrong")
	if err == nil || !strings.Contains(err.Error(), "账号或密码错误") {
		t.Fatalf("Login error = %v, want 账号或密码错误", err)
	}
}

func TestNormalizeBaseURL(t *testing.T) {
	got, err := NormalizeBaseURL(" http://127.0.0.1:8765/ ")
	if err != nil || got != "http://127.0.0.1:8765" {
		t.Fatalf("NormalizeBaseURL = %q err=%v", got, err)
	}
	for _, bad := range []string{"", "127.0.0.1:8765", "ftp://127.0.0.1", "http://"} {
		if _, err := NormalizeBaseURL(bad); err == nil {
			t.Fatalf("NormalizeBaseURL(%q) 应报错", bad)
		}
	}
}

func TestAgentWSURL(t *testing.T) {
	wsURL, err := New("https://agent.example.test:8443/prefix/", 0).AgentWSURL("tok-1")
	if err != nil {
		t.Fatal(err)
	}
	if wsURL != "wss://agent.example.test:8443/prefix/ws/agent?token=tok-1" {
		t.Fatalf("AgentWSURL = %q", wsURL)
	}
	wsURL, err = New("http://127.0.0.1:8765", 0).AgentWSURL("tk")
	if err != nil || wsURL != "ws://127.0.0.1:8765/ws/agent?token=tk" {
		t.Fatalf("AgentWSURL = %q err=%v", wsURL, err)
	}
	pageURL, err := New("https://agent.example.test:8443/prefix/", 0).PageWSURL()
	if err != nil || pageURL != "wss://agent.example.test:8443/prefix/ws" {
		t.Fatalf("PageWSURL = %q err=%v", pageURL, err)
	}
}

func TestClientUploadAndDownloadFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tk" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/ws/agent/files":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("解析 multipart 失败: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			file, header, err := r.FormFile("file")
			if err != nil {
				t.Errorf("缺少 file 字段: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer file.Close()
			data, _ := io.ReadAll(file)
			if header.Filename != "out.txt" || string(data) != "from-local" {
				t.Errorf("上传内容 = %s/%q", header.Filename, data)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []UploadedFile{{
				ID: "file-1", Name: "out.txt", Size: int64(len(data)), URL: "/ws/files/file-1",
			}}})
		case r.Method == http.MethodGet && r.URL.Path == "/ws/agent/files/file-1":
			_, _ = io.WriteString(w, "downloaded-bytes")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := New(server.URL, 0)
	uploaded, err := client.UploadFile(context.Background(), "tk", "out.txt", strings.NewReader("from-local"))
	if err != nil {
		t.Fatalf("UploadFile error = %v", err)
	}
	if uploaded.ID != "file-1" || uploaded.URL != "/ws/files/file-1" {
		t.Fatalf("UploadFile = %+v", uploaded)
	}

	dst := filepath.Join(t.TempDir(), "sub", "in.txt")
	if err := client.DownloadFile(context.Background(), "tk", "file-1", dst); err != nil {
		t.Fatalf("DownloadFile error = %v", err)
	}
	raw, err := os.ReadFile(dst)
	if err != nil || string(raw) != "downloaded-bytes" {
		t.Fatalf("下载内容 = %q err=%v", raw, err)
	}
}
