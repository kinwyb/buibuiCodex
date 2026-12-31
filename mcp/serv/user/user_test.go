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

func TestUserEmployeeQueryRequiresEmployeeNoOrName(t *testing.T) {
	tool := employeeQuery()
	cases := []serv.Param{
		{},
		{"employeeNo": " "},
		{"employee": ""},
	}
	for _, params := range cases {
		_, err := tool.Execute(&serv.UserInfo{Token: "token-1"}, params)
		if err == nil || err.Error() != "工号(employeeNo)和名称(employee)至少填写一个" {
			t.Fatalf("params=%v error = %v", params, err)
		}
	}
}

func TestUserEmployeeQuerySendsQueryParams(t *testing.T) {
	cases := []struct {
		name    string
		params  serv.Param
		wantKey string
		wantVal string
	}{
		{"按工号", serv.Param{"employeeNo": "E001"}, "employeeNo", "E001"},
		{"按名称", serv.Param{"employee": "张三"}, "employee", "张三"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/employee" {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				if got := r.URL.Query().Get(c.wantKey); got != c.wantVal {
					t.Errorf("query[%s] = %q, want %q", c.wantKey, got, c.wantVal)
				}
				if r.Header.Get("token") != "token-1" {
					t.Errorf("token header = %q", r.Header.Get("token"))
				}
				if got := r.URL.Query().Get("isAll"); got != "1" {
					t.Errorf("query[isAll] = %q, want 1", got)
				}
				_, _ = w.Write([]byte(`{"code":0,"data":[{"EmployeeNo":"E001","Employee":"张三","Department":"财务部","Sex":"男"}]}`))
			}))
			defer server.Close()
			edp.NewAPIClient(server.URL)

			output, err := employeeQuery().Execute(&serv.UserInfo{Token: "token-1"}, c.params)
			if err != nil {
				t.Fatal(err)
			}
			var envelope struct {
				Schema []any   `json:"schema"`
				Data   [][]any `json:"data"`
			}
			if err := json.Unmarshal([]byte(output), &envelope); err != nil {
				t.Fatal(err)
			}
			if len(envelope.Data) != 1 {
				t.Fatalf("data = %#v", envelope.Data)
			}
			itemSchema := envelope.Schema[2].([]any)
			fields := itemSchema[2].([]any)
			idx := -1
			for _, raw := range fields {
				field := raw.([]any)
				if field[1] == "EmployeeNo" {
					idx = int(field[0].(float64))
				}
			}
			if idx < 0 || envelope.Data[0][idx] != "E001" {
				t.Fatalf("output 缺少 EmployeeNo: %s", output)
			}
			if !strings.Contains(output, "财务部") {
				t.Fatalf("output 缺少部门: %s", output)
			}
		})
	}
}
