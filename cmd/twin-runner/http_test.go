package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestHTTPHandler(t *testing.T, cfg Config, fake *fakeBrowser, logger *slog.Logger) http.Handler {
	t.Helper()
	if logger == nil {
		logger = discardLogger()
	}
	manager := newSessionManager(cfg, fake, logger)
	return NewHTTPHandler(cfg, manager, logger)
}

func doJSONRequest(handler http.Handler, method, path, body, auth string) *httptest.ResponseRecorder {
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
}

func TestHTTPRequiresBearerOnProtectedRoutes(t *testing.T) {
	cfg := testRunnerConfig()
	fake := newFakeBrowser()
	handler := newTestHTTPHandler(t, cfg, fake, nil)

	routes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/v1/sessions/open", `{"userID":"E001","token":"tok","mode":"read"}`},
		{http.MethodPost, "/v1/sessions/active", `{"userID":"E001","active":true}`},
		{http.MethodPost, "/v1/sessions/close", `{"userID":"E001","reason":"idle"}`},
		{http.MethodPost, "/v1/sessions/close-all", `{"reason":"shutdown"}`},
		{http.MethodGet, "/v1/sessions", ""},
	}
	authHeaders := []string{"", "Bearer wrong-secret", "Basic test-runner-secret", "Bearer"}
	for _, route := range routes {
		for _, auth := range authHeaders {
			rec := doJSONRequest(handler, route.method, route.path, route.body, auth)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s auth=%q status = %d, want 401; body=%s", route.method, route.path, auth, rec.Code, rec.Body.String())
			}
			var payload errorResponse
			decodeBody(t, rec, &payload)
			if payload.Error != "unauthorized" {
				t.Fatalf("error = %q, want unauthorized", payload.Error)
			}
		}
	}
	if fake.openCount() != 0 {
		t.Fatalf("unauthorized open created %d pages", fake.openCount())
	}

	// 鉴权必须先于请求体解析。
	rec := doJSONRequest(handler, http.MethodPost, "/v1/sessions/open", `{bad-json`, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized malformed open status = %d, want 401", rec.Code)
	}

	// health 无需 Bearer。
	rec = doJSONRequest(handler, http.MethodGet, "/v1/health", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d, want 200", rec.Code)
	}
	var health Health
	decodeBody(t, rec, &health)
	if health.OK || health.BrowserConnected || health.Sessions != 0 || health.MaxPages != cfg.MaxPages {
		t.Fatalf("unexpected health = %+v", health)
	}
}

func TestHTTPOpenSessionsHealthCloseFlow(t *testing.T) {
	cfg := testRunnerConfig()
	fake := newFakeBrowser()
	handler := newTestHTTPHandler(t, cfg, fake, nil)
	auth := "Bearer " + cfg.Secret

	rec := doJSONRequest(handler, http.MethodPost, "/v1/sessions/open",
		`{"userID":"E001","token":"token-123","mode":"read"}`, auth)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
		t.Fatalf("open = %d %s", rec.Code, rec.Body.String())
	}

	rec = doJSONRequest(handler, http.MethodGet, "/v1/sessions", "", auth)
	if rec.Code != http.StatusOK {
		t.Fatalf("sessions status = %d", rec.Code)
	}
	var sessionsPayload sessionsResponse
	decodeBody(t, rec, &sessionsPayload)
	if sessionsPayload.Count != 1 || len(sessionsPayload.Sessions) != 1 || sessionsPayload.MaxPages != cfg.MaxPages {
		t.Fatalf("sessions payload = %+v", sessionsPayload)
	}
	session := sessionsPayload.Sessions[0]
	if session.UserID != "E001" || session.ViewerID != "twin-E001" || session.State != "open" || session.OpenedAt.IsZero() || session.LastActiveAt.IsZero() || session.Busy {
		t.Fatalf("session info = %+v", session)
	}

	rec = doJSONRequest(handler, http.MethodPost, "/v1/sessions/active",
		`{"userID":"E001","active":true}`, auth)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
		t.Fatalf("active true = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSONRequest(handler, http.MethodGet, "/v1/sessions", "", auth)
	decodeBody(t, rec, &sessionsPayload)
	if len(sessionsPayload.Sessions) != 1 || !sessionsPayload.Sessions[0].Busy {
		t.Fatalf("sessions after active = %+v", sessionsPayload)
	}
	rec = doJSONRequest(handler, http.MethodPost, "/v1/sessions/active",
		`{"userID":"E001","active":false}`, auth)
	if rec.Code != http.StatusOK {
		t.Fatalf("active false = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSONRequest(handler, http.MethodPost, "/v1/sessions/active",
		`{"userID":"E001_bad","active":true}`, auth)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid active userID status = %d, want 400", rec.Code)
	}

	rec = doJSONRequest(handler, http.MethodGet, "/v1/health", "", "")
	var health Health
	decodeBody(t, rec, &health)
	if rec.Code != http.StatusOK || !health.OK || !health.BrowserConnected || health.Sessions != 1 {
		t.Fatalf("health = %d %+v", rec.Code, health)
	}

	rec = doJSONRequest(handler, http.MethodPost, "/v1/sessions/close",
		`{"userID":"NOT-EXIST","reason":"idle"}`, auth)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
		t.Fatalf("close nonexistent = %d %s", rec.Code, rec.Body.String())
	}

	rec = doJSONRequest(handler, http.MethodPost, "/v1/sessions/close",
		`{"userID":"E001","reason":"idle"}`, auth)
	if rec.Code != http.StatusOK {
		t.Fatalf("close E001 = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSONRequest(handler, http.MethodGet, "/v1/sessions", "", auth)
	decodeBody(t, rec, &sessionsPayload)
	if sessionsPayload.Count != 0 || len(sessionsPayload.Sessions) != 0 {
		t.Fatalf("sessions after close = %+v", sessionsPayload)
	}

	for _, user := range []string{"A001", "B002"} {
		rec = doJSONRequest(handler, http.MethodPost, "/v1/sessions/open",
			`{"userID":"`+user+`","token":"tok"}`, auth)
		if rec.Code != http.StatusOK {
			t.Fatalf("open %s = %d %s", user, rec.Code, rec.Body.String())
		}
	}
	rec = doJSONRequest(handler, http.MethodPost, "/v1/sessions/close-all",
		`{"reason":"backend_restart"}`, auth)
	var closeAll closeAllResponse
	decodeBody(t, rec, &closeAll)
	if rec.Code != http.StatusOK || !closeAll.OK || closeAll.Closed != 2 {
		t.Fatalf("close-all = %d %+v", rec.Code, closeAll)
	}
}

func TestHTTPValidationErrors(t *testing.T) {
	cfg := testRunnerConfig()
	fake := newFakeBrowser()
	handler := newTestHTTPHandler(t, cfg, fake, nil)
	auth := "Bearer " + cfg.Secret

	openCases := []struct {
		name string
		body string
		code string
	}{
		{"invalid user id", `{"userID":"bad_id","token":"tok"}`, "invalid_user_id"},
		{"empty token", `{"userID":"E001","token":""}`, "invalid_request"},
		{"blank token", `{"userID":"E001","token":"   "}`, "invalid_request"},
		{"invalid mode", `{"userID":"E001","token":"tok","mode":"write"}`, "invalid_request"},
		{"unknown field", `{"userID":"E001","token":"tok","extra":true}`, "invalid_request"},
		{"malformed json", `{"userID":`, "invalid_request"},
		{"multiple json values", `{"userID":"E001","token":"tok"} {"x":1}`, "invalid_request"},
	}
	for _, tt := range openCases {
		t.Run(tt.name, func(t *testing.T) {
			rec := doJSONRequest(handler, http.MethodPost, "/v1/sessions/open", tt.body, auth)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
			}
			var payload errorResponse
			decodeBody(t, rec, &payload)
			if payload.OK || payload.Error != tt.code {
				t.Fatalf("payload = %+v, want error %q", payload, tt.code)
			}
		})
	}
	if fake.openCount() != 0 {
		t.Fatalf("invalid opens created %d pages", fake.openCount())
	}

	rec := doJSONRequest(handler, http.MethodPost, "/v1/sessions/close",
		`{"userID":"E001","reason":"bad"}`, auth)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid close reason status = %d", rec.Code)
	}
	rec = doJSONRequest(handler, http.MethodPost, "/v1/sessions/close",
		`{"userID":"bad_id","reason":"idle"}`, auth)
	var payload errorResponse
	decodeBody(t, rec, &payload)
	if rec.Code != http.StatusBadRequest || payload.Error != "invalid_user_id" {
		t.Fatalf("invalid close user = %d %+v", rec.Code, payload)
	}
	rec = doJSONRequest(handler, http.MethodPost, "/v1/sessions/close-all",
		`{"reason":"bad"}`, auth)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid close-all reason status = %d", rec.Code)
	}
}

func TestHTTPCapacityAndOpenFailure(t *testing.T) {
	cfg := testRunnerConfig()
	cfg.MaxPages = 1
	fake := newFakeBrowser()
	handler := newTestHTTPHandler(t, cfg, fake, nil)
	auth := "Bearer " + cfg.Secret

	rec := doJSONRequest(handler, http.MethodPost, "/v1/sessions/open",
		`{"userID":"A001","token":"tok-A"}`, auth)
	if rec.Code != http.StatusOK {
		t.Fatalf("first open = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSONRequest(handler, http.MethodPost, "/v1/sessions/open",
		`{"userID":"B002","token":"token-not-leaked"}`, auth)
	var payload errorResponse
	decodeBody(t, rec, &payload)
	if rec.Code != http.StatusTooManyRequests || payload.Error != "capacity_exhausted" {
		t.Fatalf("capacity response = %d %+v", rec.Code, payload)
	}
	if strings.Contains(rec.Body.String(), "token-not-leaked") {
		t.Fatalf("capacity response leaked token: %s", rec.Body.String())
	}

	failingCfg := testRunnerConfig()
	failingCfg.MaxPages = 2
	failingFake := newFakeBrowser()
	failingFake.setOpenErr(errors.New("navigation failed"))
	failingHandler := newTestHTTPHandler(t, failingCfg, failingFake, nil)
	rec = doJSONRequest(failingHandler, http.MethodPost, "/v1/sessions/open",
		`{"userID":"E001","token":"secret-token-body"}`, "Bearer "+failingCfg.Secret)
	decodeBody(t, rec, &payload)
	if rec.Code != http.StatusInternalServerError || payload.Error != "open_failed" {
		t.Fatalf("open failure = %d %+v", rec.Code, payload)
	}
	if strings.Contains(rec.Body.String(), "secret-token-body") {
		t.Fatalf("open failure response leaked token: %s", rec.Body.String())
	}
}

func TestHTTPContentTypeHandling(t *testing.T) {
	cfg := testRunnerConfig()
	fake := newFakeBrowser()
	handler := newTestHTTPHandler(t, cfg, fake, nil)
	auth := "Bearer " + cfg.Secret
	body := `{"userID":"E001","token":"tok"}`

	req := httptest.NewRequest(http.MethodPost, "/v1/sessions/open", strings.NewReader(body))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("text/plain status = %d, want 400", rec.Code)
	}
	if fake.openCount() != 0 {
		t.Fatal("non-JSON content type must not open page")
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/sessions/open", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("application/json; charset=utf-8 status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

func TestHTTPSessionsReturnsEmptyArray(t *testing.T) {
	cfg := testRunnerConfig()
	fake := newFakeBrowser()
	handler := newTestHTTPHandler(t, cfg, fake, nil)
	rec := doJSONRequest(handler, http.MethodGet, "/v1/sessions", "", "Bearer "+cfg.Secret)
	if rec.Code != http.StatusOK {
		t.Fatalf("sessions status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"sessions":[]`) {
		t.Fatalf("empty sessions must encode as []: %s", rec.Body.String())
	}
}

func TestHTTPDoesNotLeakTokenOrSecretInLogsOrResponses(t *testing.T) {
	cfg := testRunnerConfig()
	fake := newFakeBrowser()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	handler := newTestHTTPHandler(t, cfg, fake, logger)
	auth := "Bearer " + cfg.Secret

	const tokenOK = "very-secret-token-OK"
	rec := doJSONRequest(handler, http.MethodPost, "/v1/sessions/open",
		`{"userID":"E001","token":"`+tokenOK+`","mode":"read"}`, auth)
	if rec.Code != http.StatusOK {
		t.Fatalf("open status = %d %s", rec.Code, rec.Body.String())
	}
	doJSONRequest(handler, http.MethodPost, "/v1/sessions/close", `{"userID":"E001","reason":"idle"}`, auth)

	const tokenFail = "very-secret-token-FAIL"
	fake.setOpenErr(errors.New("browser exploded"))
	recFail := doJSONRequest(handler, http.MethodPost, "/v1/sessions/open",
		`{"userID":"E002","token":"`+tokenFail+`","mode":"read"}`, auth)
	if recFail.Code != http.StatusInternalServerError {
		t.Fatalf("failed open status = %d %s", recFail.Code, recFail.Body.String())
	}

	allOutput := rec.Body.String() + recFail.Body.String() + logBuf.String()
	for _, secret := range []string{tokenOK, tokenFail, cfg.Secret} {
		if strings.Contains(allOutput, secret) {
			t.Fatalf("secret %q leaked in responses/logs:\n%s", secret, allOutput)
		}
	}
}
