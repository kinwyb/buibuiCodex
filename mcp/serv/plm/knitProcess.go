package plm

import (
	"github.com/kinwyb/buibuiCodex/mcp/serv"
	"github.com/kinwyb/buibuiCodex/mcp/serv/openapi"
)

type KnitProcessList struct {
	Enable      int    `json:"Enable" description:"是否启用(1=启用，-1=停用,0=全部)"`
	ProductName string `json:"ProductName" description:"款式名称%"`
	ProgramName string `json:"ProgramName" description:"程序名%"`
	StyleCode   string `json:"StyleCode" description:"款号"`
}

type KnitProcessListResponse struct {
	BoreSize            string  `json:"BoreSize" description:"生克罩内径"`
	Colors              string  `json:"Colors" description:"几种颜色"`
	CreateTime          string  `json:"CreateTime" description:"创建时间"`
	CreateUser          string  `json:"CreateUser" description:"创建人"`
	Customer            string  `json:"Customer" description:"客户"`
	CustomerProductCode string  `json:"CustomerProductCode" description:"客款号"`
	DebugProgramName    string  `json:"DebugProgramName" description:"调机程序"`
	DebugProgramWeight  float64 `json:"DebugProgramWeight" description:"调机程序克重"`
	Enable              bool    `json:"Enable" description:"是否启用"`
	Humidity            string  `json:"Humidity" description:"湿度"`
	KnitColor           string  `json:"KnitColor" description:"色纱色"`
	KnitImage           string  `json:"KnitImage" description:"照片"`
	KnitProcessID       string  `json:"KnitProcessID" description:"唯一ID"`
	KnitProcessName     string  `json:"KnitProcessName" description:"工艺名称"`
	LRLine              string  `json:"LRLine" description:"热容丝"`
	MachinePin          int     `json:"MachinePin" description:"针数"`
	MachineRunSpeed     string  `json:"MachineRunSpeed" description:"机器转速"`
	MachineSize         int     `json:"MachineSize" description:"筒径"`
	MachineType         string  `json:"MachineType" description:"机型"`
	Memo                string  `json:"Memo" description:"备注"`
	ND                  string  `json:"ND" description:"难度系数"`
	OffMachineTimeVal   float64 `json:"OffMachineTimeVal" description:"下机时间"`
	OrderCode           string  `json:"OrderCode" description:"订单号"`
	OrgID               string  `json:"OrgID" description:"组织ID"`
	OutMachineWeight    float64 `json:"OutMachineWeight" description:"布胚下机克重"`
	PartName            string  `json:"PartName" description:"部件名称"`
	PartSize            string  `json:"PartSize" description:"部件尺码"`
	ProductColor        string  `json:"ProductColor" description:"大货颜色"`
	ProductLoss         string  `json:"ProductLoss" description:"产品损耗"`
	ProductName         string  `json:"ProductName" description:"款式名称"`
	ProductType         string  `json:"ProductType" description:"产品类型"`
	ProgramName         string  `json:"ProgramName" description:"程序名称"`
	RatioVal            string  `json:"RatioVal" description:"比例"`
	RouteMemo           string  `json:"RouteMemo" description:"穿线要求"`
	SBLine              string  `json:"SBLine" description:"锁边线"`
	SPProcess           string  `json:"SPProcess" description:"毛坯工艺"`
	SquareWeight        string  `json:"SquareWeight" description:"平方克重"`
	StyleCode           string  `json:"StyleCode" description:"款号"`
	Temperature         string  `json:"Temperature" description:"温度"`
	UpdateTime          string  `json:"UpdateTime" description:"更新时间"`
	UpdateUser          string  `json:"UpdateUser" description:"更新人"`
	Version             string  `json:"Version" description:"版本"`
	WeightAllowance     string  `json:"WeightAllowance" description:"克重公差值"`
	WorkMemo            string  `json:"WorkMemo" description:"生产注意事项"`
	YLRatio             string  `json:"YLRatio" description:"原料配比"`
	ZKLine              string  `json:"ZKLine" description:"扎口线"`
}

func knitProcessList() serv.IMcpTool {
	return openapi.NewTypedRequestResponseOpenAPITool[KnitProcessList, []KnitProcessListResponse](openapi.OpenAPIToolSpec{
		Name:        "plm_knit_process_list",
		Description: "PLM 织造工艺单列表,列表存在基础信息。如果需要获取工艺的详细数据,请根据列表返回的KnitProcessID去请求plm_knit_process_info获取",
		Method:      "POST",
		Path:        "/plm/design/knitProcess/list",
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

type KnitProcessInfoReq struct {
	ProcessID string `json:"processID" description:"织造工艺单"`
}

type KnitProcessInfoMaterialsItem struct {
	ComponentVal          string `json:"ComponentVal" description:"成分比"`
	CreateTime            string `json:"CreateTime" description:"创建时间"`
	CreateUser            string `json:"CreateUser" description:"创建人"`
	KnitProcessMaterialID string `json:"KnitProcessMaterialID" description:"唯一ID"`
	Loss                  string `json:"Loss" description:"损耗"`
	MaterialCode          string `json:"MaterialCode" description:"物料编码"`
	MaterialName          string `json:"MaterialName" description:"物料名称"`
	MaterialSpec          string `json:"MaterialSpec" description:"物料规格"`
	MaterialType          string `json:"MaterialType" description:"物料型号"`
	MaterialVID           string `json:"MaterialVID" description:"物料ID"`
	Memo                  string `json:"Memo" description:"备注"`
	Productor             string `json:"Productor" description:"供应商"`
	ProductorID           string `json:"ProductorID" description:"供应商"`
	SortNo                int    `json:"SortNo" description:"序号"`
	Tension               string `json:"Tension" description:"张力"`
	Unit                  string `json:"Unit" description:"单位"`
	UnitID                string `json:"UnitID" description:"单位ID"`
	UpdateTime            string `json:"UpdateTime" description:"更新时间"`
	UpdateUser            string `json:"UpdateUser" description:"更新人"`
	UpdateUserNo          string `json:"UpdateUserNo" description:"更新人工号"`
	VFree1                string `json:"VFree1" description:"辅助属性1"`
	VFree1Name            string `json:"VFree1Name" description:"辅助属性1"`
	VFree4                string `json:"VFree4" description:"批次ID"`
	VFree4Name            string `json:"VFree4Name" description:"批次"`
	VFree5                string `json:"VFree5" description:"辅助属性5"`
	VFree5Name            string `json:"VFree5Name" description:"辅助属性5"`
	VFree6                string `json:"VFree6" description:"颜色ID"`
	VFree6Name            string `json:"VFree6Name" description:"颜色"`
	VFree7                string `json:"VFree7" description:"尺码ID"`
	VFree7Name            string `json:"VFree7Name" description:"尺码"`
	VFree8                string `json:"VFree8" description:"辅助属性8"`
	VFree8Name            string `json:"VFree8Name" description:"辅助属性8"`
	VFree9                string `json:"VFree9" description:"辅助属性9"`
	VFree9Name            string `json:"VFree9Name" description:"辅助属性9"`
}

type KnitProcessInfoSizeSpecsItem struct {
	Allowance             string `json:"Allowance" description:"公差值"`
	CompSize              string `json:"CompSize" description:"定型尺寸"`
	CreateTime            string `json:"CreateTime" description:"创建时间"`
	CreateUser            string `json:"CreateUser" description:"创建人"`
	CreateUserNo          string `json:"CreateUserNo" description:"创建人工号"`
	DyeBackSize           string `json:"DyeBackSize" description:"回染尺寸"`
	EndProduct            string `json:"EndProduct" description:"成品"`
	HotDownSize           string `json:"HotDownSize" description:"热下机"`
	KnitProcessSizeSpecID string `json:"KnitProcessSizeSpecID" description:"唯一ID"`
	Memo                  string `json:"Memo" description:"备注"`
	SortNo                int    `json:"SortNo" description:"序号"`
	SpecID                string `json:"SpecID" description:"部位ID"`
	SpecName              string `json:"SpecName" description:"部位名称"`
	Unit                  string `json:"Unit" description:"单位"`
	UpdateTime            string `json:"UpdateTime" description:"更新时间"`
	UpdateUser            string `json:"UpdateUser" description:"更新人"`
}

type KnitProcessInfo struct {
	BoreSize            string                         `json:"BoreSize" description:"生克罩内径"`
	Colors              string                         `json:"Colors" description:"几种颜色"`
	CreateTime          string                         `json:"CreateTime" description:"创建时间"`
	CreateUser          string                         `json:"CreateUser" description:"创建人"`
	Customer            string                         `json:"Customer" description:"客户"`
	CustomerProductCode string                         `json:"CustomerProductCode" description:"客款号"`
	DebugProgramName    string                         `json:"DebugProgramName" description:"调机程序"`
	DebugProgramWeight  float64                        `json:"DebugProgramWeight" description:"调机程序克重"`
	Enable              bool                           `json:"Enable" description:"是否启用"`
	Humidity            string                         `json:"Humidity" description:"湿度"`
	KnitColor           string                         `json:"KnitColor" description:"色纱色"`
	KnitImage           string                         `json:"KnitImage" description:"照片"`
	KnitProcessID       string                         `json:"KnitProcessID" description:"唯一ID"`
	KnitProcessName     string                         `json:"KnitProcessName" description:"工艺名称"`
	LRLine              string                         `json:"LRLine" description:"热容丝"`
	MachinePin          int                            `json:"MachinePin" description:"针数"`
	MachineRunSpeed     string                         `json:"MachineRunSpeed" description:"机器转速"`
	MachineSize         int                            `json:"MachineSize" description:"筒径"`
	MachineType         string                         `json:"MachineType" description:"机型"`
	Materials           []KnitProcessInfoMaterialsItem `json:"Materials" description:"原料"`
	Memo                string                         `json:"Memo" description:"备注"`
	ND                  string                         `json:"ND" description:"难度系数"`
	OffMachineTimeVal   float64                        `json:"OffMachineTimeVal" description:"下机时间"`
	OrderCode           string                         `json:"OrderCode" description:"订单号"`
	OrgID               string                         `json:"OrgID" description:"组织ID"`
	OutMachineWeight    float64                        `json:"OutMachineWeight" description:"布胚下机克重"`
	PartName            string                         `json:"PartName" description:"部件名称"`
	PartSize            string                         `json:"PartSize" description:"部件尺码"`
	ProductColor        string                         `json:"ProductColor" description:"大货颜色"`
	ProductLoss         string                         `json:"ProductLoss" description:"产品损耗"`
	ProductName         string                         `json:"ProductName" description:"款式名称"`
	ProductType         string                         `json:"ProductType" description:"产品类型"`
	ProgramName         string                         `json:"ProgramName" description:"程序名称"`
	RatioVal            string                         `json:"RatioVal" description:"比例"`
	RouteMemo           string                         `json:"RouteMemo" description:"穿线要求"`
	SBLine              string                         `json:"SBLine" description:"锁边线"`
	SPProcess           string                         `json:"SPProcess" description:"毛坯工艺"`
	SizeSpecs           []KnitProcessInfoSizeSpecsItem `json:"SizeSpecs" description:"尺寸规格"`
	SquareWeight        string                         `json:"SquareWeight" description:"平方克重"`
	StyleCode           string                         `json:"StyleCode" description:"款号"`
	Temperature         string                         `json:"Temperature" description:"温度"`
	UpdateTime          string                         `json:"UpdateTime" description:"更新时间"`
	UpdateUser          string                         `json:"UpdateUser" description:"更新人"`
	Version             string                         `json:"Version" description:"版本"`
	WeightAllowance     string                         `json:"WeightAllowance" description:"克重公差值"`
	WorkMemo            string                         `json:"WorkMemo" description:"生产注意事项"`
	YLRatio             string                         `json:"YLRatio" description:"原料配比"`
	ZKLine              string                         `json:"ZKLine" description:"扎口线"`
}

func knitProcessInfo() serv.IMcpTool {
	return openapi.NewTypedRequestResponseOpenAPITool[KnitProcessInfoReq, KnitProcessInfo](openapi.OpenAPIToolSpec{
		Name:        "plm_knit_process_info",
		Description: "PLM 织造工艺单详细数据,参数processID可以通过plm_knit_process_list获取",
		Method:      "GET",
		Path:        "/plm/design/knitProcess/info",
		Binding: openapi.OpenAPIRequestBinding{
			Query: map[string]string{"processID": "processID"},
		},
	})
}
