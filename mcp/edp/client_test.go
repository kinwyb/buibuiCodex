package edp

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDoClientKeepsDataAndPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{"code":"M001"},"page":{"page":2,"total":20}}`))
	}))
	defer server.Close()
	NewAPIClient(server.URL)

	response, err := DoClient[json.RawMessage](NewRequest(http.MethodGet, "/nc/material/query"))
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]string
	if err := json.Unmarshal(response.Data, &data); err != nil {
		t.Fatal(err)
	}
	if data["code"] != "M001" {
		t.Fatalf("data = %#v", data)
	}
	var page map[string]int
	if err := json.Unmarshal(response.Page, &page); err != nil {
		t.Fatal(err)
	}
	if page["page"] != 2 || page["total"] != 20 {
		t.Fatalf("page = %#v", page)
	}
}

func TestDoClientReturnsBusinessError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":10001,"errmsg":"用户未登入"}`))
	}))
	defer server.Close()
	NewAPIClient(server.URL)

	if _, err := DoClient[json.RawMessage](NewRequest(http.MethodGet, "/login/userInfo")); err == nil || err.Error() != "用户未登入" {
		t.Fatalf("error = %v", err)
	}
}

func TestDoClientLogsFullRequestWithToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":null}`))
	}))
	defer server.Close()
	NewAPIClient(server.URL)

	var buf bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(original) })

	req := NewRequest(http.MethodPost, "/nc/material/query",
		WithToken("token-1"),
		WithQueryParams(map[string]string{"page": "2"}),
		WithBody(map[string]string{"code": "M001"}),
	)
	if _, err := DoClient[json.RawMessage](req); err != nil {
		t.Fatal(err)
	}

	logged := buf.String()
	for _, want := range []string{
		"edp 请求",
		"method=POST",
		"url=\"" + server.URL + "/nc/material/query?page=2\"",
		"token=token-1",
		`body="{\"code\":\"M001\"}"`,
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("日志缺少 %q, 实际日志: %s", want, logged)
		}
	}
}
