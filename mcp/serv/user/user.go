package user

import (
	"errors"
	"strings"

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

type employeeQueryRequest struct {
	EmployeeNo string `json:"employeeNo,omitempty" description:"员工工号"`
	Employee   string `json:"employee,omitempty" description:"员工名称"`
}

// employeeResponse 员工基本信息（/employee 返回）。
type employeeResponse struct {
	EmployeeNo     string `json:"EmployeeNo" description:"工号"`
	Employee       string `json:"Employee" description:"名称"`
	DepartmentNo   string `json:"DepartmentNo" description:"部门编号"`
	Department     string `json:"Department" description:"部门名称"`
	PrDepartment   string `json:"PrDepartment" description:"上级部门"`
	EmployeeStatus string `json:"EmployeeStatus" description:"职位状态"`
	Sex            string `json:"Sex" description:"性别"`
	People         string `json:"People" description:"民族"`
	WorkNo         string `json:"WorkNo" description:"考勤编号"`
	SocialNo       string `json:"SocialNo" description:"组号"`
	Born           string `json:"Born" description:"出生年月"`
}

// employeeQuery 根据工号或名称查询员工基本信息。
func employeeQuery() serv.IMcpTool {
	return openapi.NewTypedRequestResponseOpenAPITool[employeeQueryRequest, []employeeResponse](openapi.OpenAPIToolSpec{
		Name:        "user_employee_query",
		Description: "根据员工工号或员工名称查询员工基本信息，工号(employeeNo)和名称(employee)至少填写一个",
		Method:      "GET",
		Path:        "/employee",
		Binding: openapi.OpenAPIRequestBinding{
			Query: map[string]string{"employeeNo": "employeeNo", "employee": "employee", "isAll": "isAll"},
		},
		PrepareParams: func(info *serv.UserInfo, params serv.Param) (serv.Param, error) {
			employeeNo, _ := params.Get[string]("employeeNo")
			employee, _ := params.Get[string]("employee")
			if strings.TrimSpace(employeeNo) == "" && strings.TrimSpace(employee) == "" {
				return nil, errors.New("工号(employeeNo)和名称(employee)至少填写一个")
			}
			return params, nil
		},
		FixedParams: map[string]any{
			"isAll": 1,
		},
	})
}

// InitTool 初始化工具。
func InitTool() {
	serv.RegisterTool(userInfo())
	serv.RegisterTool(employeeQuery())
}
