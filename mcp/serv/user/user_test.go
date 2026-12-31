package user

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kinwyb/buibuiCodex/mcp/edp"
	"github.com/kinwyb/buibuiCodex/mcp/serv"
)

func TestUserInfoCallsUserInfoEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/login/userInfo" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if r.Header.Get("token") != "token-1" {
			t.Errorf("token header = %q", r.Header.Get("token"))
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{
			"EmpID":"E001",
			"EmpName":"张三",
			"UserID":"user-1",
			"OrgID":"org-1",
			"Orgs":["org-1"],
			"RoleIDs":["r1"],
			"RoleDepartmentIDs":["d1"],
			"RoleDepartmentNos":["d01"],
			"RoomCode":"YW",
			"Language":"zh",
			"ServerMode":"prod",
			"RequestSucc":true,
			"Token":"edp-secret-token"
		}}`))
	}))
	defer server.Close()
	edp.NewAPIClient(server.URL)

	output, err := userInfo().Execute(&serv.UserInfo{UserID: "user-1", Token: "token-1"}, serv.Param{})
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(output), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Data["员工工号"] != "E001" || envelope.Data["员工名称"] != "张三" {
		t.Fatalf("data = %#v", envelope.Data)
	}
	if strings.Contains(output, "edp-secret-token") {
		t.Fatalf("output 不应包含 token: %s", output)
	}
}

func TestUserInfoRejectsUnsuccessfulRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{"RequestSucc":false}}`))
	}))
	defer server.Close()
	edp.NewAPIClient(server.URL)

	_, err := userInfo().Execute(&serv.UserInfo{Token: "token-1"}, serv.Param{})
	if err == nil || err.Error() != "获取用户信息失败" {
		t.Fatalf("error = %v", err)
	}
}
