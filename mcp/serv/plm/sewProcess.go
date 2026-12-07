package plm

import (
	"github.com/kinwyb/buibuiCodex/mcp/serv"
	"github.com/kinwyb/buibuiCodex/mcp/serv/openapi"
)

type SewProcessList struct {
	ProductName string `json:"ProductName" description:"款式名称"`
	StyleCode   string `json:"StyleCode" description:"款号"`
}

type SewProcessListResponse struct {
	Color              string  `json:"Color" description:"颜色"`
	CreateTime         string  `json:"CreateTime" description:"创建时间"`
	CreateUser         string  `json:"CreateUser" description:"创建人"`
	Customer           string  `json:"Customer" description:"客户"`
	OrderCode          string  `json:"OrderCode" description:"订单号"`
	OrgID              string  `json:"OrgID" description:"组织ID"`
	ProductName        string  `json:"ProductName" description:"款式名称"`
	ProductType        string  `json:"ProductType" description:"产品类型"`
	SewImage           string  `json:"SewImage" description:"缝制图片"`
	SewMemo            string  `json:"SewMemo" description:"缝制要求"`
	SewProcessID       string  `json:"SewProcessID" description:"缝制工艺单ID"`
	SewProcessName     string  `json:"SewProcessName" description:"缝制工艺单名称"`
	SewProcessWorkID   string  `json:"SewProcessWorkID" description:"工艺路线ID"`
	SewProcessWorkName string  `json:"SewProcessWorkName" description:"工艺路线名称"`
	Size               string  `json:"Size" description:"尺码"`
	SizeID             string  `json:"SizeID" description:"尺码ID"`
	StyleCode          string  `json:"StyleCode" description:"款号"`
	TotalGj            float64 `json:"TotalGj" description:"总工价"`
	TotalGs            float64 `json:"TotalGs" description:"总工时"`
	UpdateTime         string  `json:"UpdateTime" description:"更新时间"`
	UpdateUser         string  `json:"UpdateUser" description:"更新人"`
	Version            string  `json:"Version" description:"版本号"`
}

func sewProcessList() serv.IMcpTool {
	return openapi.NewTypedRequestResponseOpenAPITool[SewProcessList, []SewProcessListResponse](openapi.OpenAPIToolSpec{
		Name:        "plm_sew_process_list",
		Description: "PLM 缝制工艺单列表,该列表返回基础数据。如需查看详细信息请用返回结果中的SewProcessID调用plm_sew_process_info获取",
		Method:      "POST",
		Path:        "/plm/design/sewProcess/list",
		Binding: openapi.OpenAPIRequestBinding{
			Query:   map[string]string{"page": "page", "pageSize": "pageSize"},
			BodyAll: true,
		},
		FixedParams: map[string]any{
			"pageSize": "100",
			"page":     "1",
		},
	})
}

type SewProcessInfoRequest struct {
	ProcessID string `json:"processID" description:"缝制工艺单ID"`
}

type SewProcessInfoFJStepItem struct {
	BM                   float64 `json:"BM" description:"BM时间"`
	CreateTime           string  `json:"CreateTime" description:"创建时间"`
	CreateUser           string  `json:"CreateUser" description:"创建人"`
	GJ                   float64 `json:"GJ" description:"工价"`
	GS                   float64 `json:"GS" description:"标准工时"`
	Memo                 string  `json:"Memo" description:"操作要求"`
	ND                   string  `json:"ND" description:"难度"`
	PinSpec              string  `json:"PinSpec" description:"用针型号"`
	PinWidth             string  `json:"PinWidth" description:"针距"`
	RowNo                int     `json:"RowNo" description:"序号"`
	SewProcessWorkStepID string  `json:"SewProcessWorkStepID" description:"缝制工艺工序ID"`
	TestVal              string  `json:"TestVal" description:"测试"`
	UpdateTime           string  `json:"UpdateTime" description:"更新时间"`
	UpdateUser           string  `json:"UpdateUser" description:"更新人"`
	WorkDesc             string  `json:"WorkDesc" description:"工艺描述"`
	WorkGroup            string  `json:"WorkGroup" description:"车种"`
	WorkName             string  `json:"WorkName" description:"工序名称"`
	WorkQty              string  `json:"WorkQty" description:"产量"`
}

type SewProcessInfoJYStepItem struct {
	BM                   float64 `json:"BM" description:"BM时间"`
	CreateTime           string  `json:"CreateTime" description:"创建时间"`
	CreateUser           string  `json:"CreateUser" description:"创建人"`
	GJ                   float64 `json:"GJ" description:"工价"`
	GS                   float64 `json:"GS" description:"标准工时"`
	Memo                 string  `json:"Memo" description:"操作要求"`
	ND                   string  `json:"ND" description:"难度"`
	PinSpec              string  `json:"PinSpec" description:"用针型号"`
	PinWidth             string  `json:"PinWidth" description:"针距"`
	RowNo                int     `json:"RowNo" description:"序号"`
	SewProcessWorkStepID string  `json:"SewProcessWorkStepID" description:"缝制工艺工序ID"`
	TestVal              string  `json:"TestVal" description:"测试"`
	UpdateTime           string  `json:"UpdateTime" description:"更新时间"`
	UpdateUser           string  `json:"UpdateUser" description:"更新人"`
	WorkDesc             string  `json:"WorkDesc" description:"工艺描述"`
	WorkGroup            string  `json:"WorkGroup" description:"车种"`
	WorkName             string  `json:"WorkName" description:"工序名称"`
	WorkQty              string  `json:"WorkQty" description:"产量"`
}

type SewProcessInfoMaterialsItem struct {
	CreateTime           string `json:"CreateTime" description:"创建时间"`
	CreateUser           string `json:"CreateUser" description:"创建人"`
	Loss                 string `json:"Loss" description:"损耗"`
	MaterialCode         string `json:"MaterialCode" description:"物料编码"`
	MaterialName         string `json:"MaterialName" description:"物料名称"`
	MaterialSpec         string `json:"MaterialSpec" description:"物料规格"`
	MaterialType         string `json:"MaterialType" description:"物料型号"`
	MaterialVID          string `json:"MaterialVID" description:"物料ID"`
	Memo                 string `json:"Memo" description:"备注"`
	Num                  string `json:"Num" description:"单位用量"`
	Productor            string `json:"Productor" description:"供应商"`
	SewProcessMaterialID string `json:"SewProcessMaterialID" description:"唯一ID(空代表新增)"`
	SortNo               int    `json:"SortNo" description:"序号"`
	Unit                 string `json:"Unit" description:"单位"`
	UpdateTime           string `json:"UpdateTime" description:"更新时间"`
	UpdateUser           string `json:"UpdateUser" description:"更新人"`
	VFree1               string `json:"VFree1" description:"辅助属性1"`
	VFree1Name           string `json:"VFree1Name" description:"辅助属性1"`
	VFree4               string `json:"VFree4" description:"辅助属性4"`
	VFree4Name           string `json:"VFree4Name" description:"辅助属性4"`
	VFree5               string `json:"VFree5" description:"辅助属性5"`
	VFree5Name           string `json:"VFree5Name" description:"辅助属性5"`
	VFree6               string `json:"VFree6" description:"颜色ID"`
	VFree6Name           string `json:"VFree6Name" description:"颜色"`
	VFree7               string `json:"VFree7" description:"尺码ID"`
	VFree7Name           string `json:"VFree7Name" description:"尺码"`
	VFree8               string `json:"VFree8" description:"辅助属性8"`
	VFree8Name           string `json:"VFree8Name" description:"辅助属性8"`
	VFree9               string `json:"VFree9" description:"辅助属性9"`
	VFree9Name           string `json:"VFree9Name" description:"辅助属性9"`
}

type SewProcessInfoSewStepItem struct {
	BM                   float64 `json:"BM" description:"BM时间"`
	CreateTime           string  `json:"CreateTime" description:"创建时间"`
	CreateUser           string  `json:"CreateUser" description:"创建人"`
	GJ                   float64 `json:"GJ" description:"工价"`
	GS                   float64 `json:"GS" description:"标准工时"`
	Memo                 string  `json:"Memo" description:"操作要求"`
	ND                   string  `json:"ND" description:"难度"`
	PinSpec              string  `json:"PinSpec" description:"用针型号"`
	PinWidth             string  `json:"PinWidth" description:"针距"`
	RowNo                int     `json:"RowNo" description:"序号"`
	SewProcessWorkStepID string  `json:"SewProcessWorkStepID" description:"缝制工艺工序ID"`
	TestVal              string  `json:"TestVal" description:"测试"`
	UpdateTime           string  `json:"UpdateTime" description:"更新时间"`
	UpdateUser           string  `json:"UpdateUser" description:"更新人"`
	WorkDesc             string  `json:"WorkDesc" description:"工艺描述"`
	WorkGroup            string  `json:"WorkGroup" description:"车种"`
	WorkName             string  `json:"WorkName" description:"工序名称"`
	WorkQty              string  `json:"WorkQty" description:"产量"`
}

type SewProcessInfoXJStepItem struct {
	BM                   float64 `json:"BM" description:"BM时间"`
	CreateTime           string  `json:"CreateTime" description:"创建时间"`
	CreateUser           string  `json:"CreateUser" description:"创建人"`
	GJ                   float64 `json:"GJ" description:"工价"`
	GS                   float64 `json:"GS" description:"标准工时"`
	Memo                 string  `json:"Memo" description:"操作要求"`
	ND                   string  `json:"ND" description:"难度"`
	PinSpec              string  `json:"PinSpec" description:"用针型号"`
	PinWidth             string  `json:"PinWidth" description:"针距"`
	RowNo                int     `json:"RowNo" description:"序号"`
	SewProcessWorkStepID string  `json:"SewProcessWorkStepID" description:"缝制工艺工序ID"`
	TestVal              string  `json:"TestVal" description:"测试"`
	UpdateTime           string  `json:"UpdateTime" description:"更新时间"`
	UpdateUser           string  `json:"UpdateUser" description:"更新人"`
	WorkDesc             string  `json:"WorkDesc" description:"工艺描述"`
	WorkGroup            string  `json:"WorkGroup" description:"车种"`
	WorkName             string  `json:"WorkName" description:"工序名称"`
	WorkQty              string  `json:"WorkQty" description:"产量"`
}

type SewProcessInfo struct {
	Color              string                        `json:"Color" description:"颜色"`
	CreateTime         string                        `json:"CreateTime" description:"创建时间"`
	CreateUser         string                        `json:"CreateUser" description:"创建人"`
	Customer           string                        `json:"Customer" description:"客户"`
	OrderCode          string                        `json:"OrderCode" description:"订单号"`
	OrgID              string                        `json:"OrgID" description:"组织ID"`
	ProductName        string                        `json:"ProductName" description:"款式名称"`
	ProductType        string                        `json:"ProductType" description:"产品类型"`
	SewImage           string                        `json:"SewImage" description:"缝制图片"`
	SewMemo            string                        `json:"SewMemo" description:"缝制要求"`
	SewProcessID       string                        `json:"SewProcessID" description:"缝制工艺单ID"`
	SewProcessName     string                        `json:"SewProcessName" description:"缝制工艺单名称"`
	SewProcessWorkID   string                        `json:"SewProcessWorkID" description:"工艺路线ID"`
	SewProcessWorkName string                        `json:"SewProcessWorkName" description:"工艺路线名称"`
	Size               string                        `json:"Size" description:"尺码"`
	StyleCode          string                        `json:"StyleCode" description:"款号"`
	TotalGj            float64                       `json:"TotalGj" description:"总工价"`
	TotalGs            float64                       `json:"TotalGs" description:"总工时"`
	UpdateTime         string                        `json:"UpdateTime" description:"更新时间"`
	UpdateUser         string                        `json:"UpdateUser" description:"更新人"`
	Version            string                        `json:"Version" description:"版本号"`
	Materials          []SewProcessInfoMaterialsItem `json:"Materials" description:"物料信息"`
	FJStep             []SewProcessInfoFJStepItem    `json:"FJStep" description:"分检工艺"`
	XJStep             []SewProcessInfoXJStepItem    `json:"XJStep" description:"修剪工艺"`
	SewStep            []SewProcessInfoSewStepItem   `json:"SewStep" description:"缝制工艺"`
	JYStep             []SewProcessInfoJYStepItem    `json:"JYStep" description:"检验工艺"`
}

func sewProcessInfo() serv.IMcpTool {
	return openapi.NewTypedRequestResponseOpenAPITool[SewProcessInfoRequest, SewProcessInfo](openapi.OpenAPIToolSpec{
		Name:        "plm_sew_process_info",
		Description: "PLM 缝制工艺详情,参数processID可以通过plm_sew_process_list获取",
		Method:      "GET",
		Path:        "/plm/design/sewProcess/info",
		Binding: openapi.OpenAPIRequestBinding{
			Query: map[string]string{"processID": "processID"},
		},
	})
}
