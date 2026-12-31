package user

import (
	"errors"

	"github.com/kinwyb/buibuiCodex/mcp/serv"
	"github.com/kinwyb/buibuiCodex/mcp/serv/openapi"
)

// userInfoResponse 用户账户基本信息（/login/userInfo 返回）。
type userInfoResponse struct {
	EmpID             string   `json:"EmpID" description:"员工工号"`
	EmpName           string   `json:"EmpName" description:"员工名称"`
	UserID            string   `json:"UserID" description:"用户ID"`
	OrgID             string   `json:"OrgID" description:"所属组织ID"`
	Orgs              []string `json:"Orgs" description:"所属组织ID列表"`
	RoleIDs           []string `json:"RoleIDs" description:"权限组ID"`
	RoleDepartmentIDs []string `json:"RoleDepartmentIDs" description:"权限部门ID"`
	RoleDepartmentNos []string `json:"RoleDepartmentNos" description:"权限部门编号"`
	RoomCode          string   `json:"RoomCode" description:"工厂"`
	Language          string   `json:"Language" description:"语言"`
	ServerMode        string   `json:"ServerMode" description:"服务模式"`
	RequestSucc       bool     `json:"RequestSucc" description:"请求是否成功"`
}

// userInfo 当前登录用户的账户基本信息。
func userInfo() serv.IMcpTool {
	return openapi.NewTypedRequestResponseOpenAPITool[openapi.EmptyRequest, userInfoResponse](openapi.OpenAPIToolSpec{
		Name:        "user_info",
		Description: "获取当前登录用户的账户基本信息，包含员工工号、姓名、所属组织、权限组与权限部门",
		Method:      "GET",
		Path:        "/login/userInfo",
	}).OnResponse(func(info *serv.UserInfo, data userInfoResponse) (userInfoResponse, error) {
		if !data.RequestSucc {
			return data, errors.New("获取用户信息失败")
		}
		return data, nil
	})
}

// InitTool 初始化工具。
func InitTool() {
	serv.RegisterTool(userInfo())
}
