package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"gitee.com/kinwyb/conv"
	"github.com/kinwyb/buibuiCodex/mcp/edp"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

var tools []IMcpTool

// UserInfo 用户信息
type UserInfo struct {
	UserID string
	Token  string
}

type IMcpTool interface {
	// Name 工具名称
	Name() string

	// Description 工具描述
	Description() string

	// Parameters JSON Schema 参数定义
	Parameters() *common.ToolInput

	// Execute 执行工具
	Execute(info *UserInfo, params Param) (string, error)
}

// IRawParametersTool 使用原始 JSON Schema 定义工具参数。
// 用于承载 Swagger 生成工具中的对象、数组等复杂参数结构。
type IRawParametersTool interface {
	RawParameters() json.RawMessage
}

// RegisterTool 注册工具
func RegisterTool(tool IMcpTool) {
	tools = append(tools, tool)
}

// McpTools 获取mcp工具
func McpTools() []server.ServerTool {
	var result []server.ServerTool
	for _, tool := range tools {
		result = append(result, buildMcpTool(tool))
	}
	return result
}

func buildMcpTool(tool IMcpTool) server.ServerTool {
	var schema json.RawMessage
	if rawTool, ok := tool.(IRawParametersTool); ok {
		schema = rawTool.RawParameters()
	}
	if len(schema) == 0 {
		params := tool.Parameters()
		if params == nil {
			params = &common.ToolInput{
				Type: "object",
			}
		}
		encoded, err := json.Marshal(params)
		if err != nil {
			panic(fmt.Sprintf("工具 %s 参数 schema 序列化失败: %v", tool.Name(), err))
		}
		schema = encoded
	}
	if !json.Valid(schema) {
		panic(fmt.Sprintf("工具 %s 参数 schema 不是合法 JSON", tool.Name()))
	}
	t := mcp.NewToolWithRawSchema(tool.Name(), tool.Description(), schema)
	return server.ServerTool{
		Tool: t,
		Handler: func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			slog.Debug("mcp call tool", "name", tool.Name())
			defer slog.Debug("mcp call tool [" + tool.Name() + "] finished")
			var userID, userSource string
			// 查询请求头是否附带了状态数据，如果存在，从请求头的状态数据获取用户信息
			if UserQueryFun != nil && request.Params.Meta != nil && len(request.Params.Meta.AdditionalFields) > 0 {
				if threadID, ok := request.Params.Meta.AdditionalFields["threadId"].(string); ok {
					if id := UserQueryFun(ctx, threadID); id != "" {
						userID = id
						userSource = "thread:" + threadID
					}
				}
			}
			if userID == "" { // 没有获取到用户信息的，从上下文中获取
				user := ctx.Value("user")
				if user != nil {
					if id, ok := user.(string); ok && id != "" {
						userID = id
						userSource = "token"
					}
				}
			}
			if userID == "" { //获取不到用户信息返回无效请求
				return nil, errors.New("invalid request")
			}

			token, err := edp.GetToken(userID, true)
			if err != nil {
				slog.Warn("mcp 工具获取 token 失败",
					"tool", tool.Name(), "userID", userID, "source", userSource,
					"auth", ctx.Value("authInfo"), "error", err)
				return nil, fmt.Errorf("获取 token 失败(userID=%s, source=%s): %w", userID, userSource, err)
			}
			result, err := tool.Execute(&UserInfo{
				UserID: userID,
				Token:  token,
			}, request.GetArguments())
			if err != nil {
				return nil, err
			}
			output := bigDataHandler(result)
			return mcp.NewToolResultText(output), nil
		},
	}
}

// TmpDir 临时文件路径
var TmpDir string
var TmpUrl string

// UserQueryFun 用户查询对象
var UserQueryFun func(ctx context.Context, threadID string) string

func OrgID(org string) string {
	if org == "越南" || org == "BANGJIE KNITTING(Viet Nam)COMPANY LIMITED/棒杰针织（越南）有限公司" {
		return "0001E610000000KWHO9D"
	}
	return "0001E610000000KO20VW"
}

func OrgName(org string) string {
	if org == "0001E610000000KWHO9D" || org == "越南" {
		return "BANGJIE KNITTING(Viet Nam)COMPANY LIMITED/棒杰针织（越南）有限公司"
	}
	return "浙江棒杰数码针织品有限公司"
}

// 大数据处理，如果data内容过大就存储临时文件并返回提示
func bigDataHandler(data string) string {
	if len([]byte(data)) < 5*1024 { //小于5k内容的，直接返回
		return data
	}
	tb := dataJson{}
	if err := json.Unmarshal([]byte(data), &tb); err != nil || len(tb.Columns) == 0 {
		// 非 columns/data 表格结构（例如 schema-data/v2）已由工具自行压缩或落盘，保持原样返回
		return data
	}
	fileName := fmt.Sprintf("%d.json", time.Now().UnixNano())
	fileUrl := TmpUrl + "?file=" + time.Now().Format("20060102") + fileName
	// 执行存入临时文件逻辑...
	if TmpDir == "" {
		exePath, err := os.Executable()
		if err != nil {
			return data
		}
		binDir := filepath.Dir(exePath)
		TmpDir = filepath.Join(binDir, "tmp")
	}
	fileDir := filepath.Join(TmpDir, time.Now().Format(time.DateOnly))
	if err := os.MkdirAll(fileDir, 0755); err != nil {
		return data
	}
	fileName = filepath.Join(fileDir, fileName)
	if err := os.WriteFile(fileName, []byte(data), 0644); err != nil {
		return data
	}
	sb := &strings.Builder{}
	sb.WriteString("### 完整数据位置\n完整数据: ")
	sb.WriteString(fileUrl)
	sb.WriteString(fmt.Sprintf("\n大小: %d | 行数: %d\n\n", len(data), len(tb.Data)))
	//sb.WriteString("### 数据表头字段\n")
	//sb.WriteString(strings.Join(tb.Columns, ","))
	//sb.WriteString("\n\n")
	if len(tb.Data) > 3 {
		sb.WriteString("### 真实的JSON结构及样本(仅展示data的前3条)\n```json\n")
		maxLen := min(len(tb.Data)-1, 3)
		topData := tb.Data[:maxLen]
		tmpData := dataJson{
			Columns: tb.Columns,
			Data:    topData,
		}
		bs, _ := json.MarshalIndent(tmpData, "", "  ")
		sb.WriteString(string(bs))
		sb.WriteString("\n```\n\n")
	}
	sb.WriteString("### 必须遵守的操作流程\n" +
		"1. 不要尝试从本响应来推断或回答关于完整数据的问题\n" +
		"2. 不要尝试将完整的文件内容加载到上下文中,请按需读取或用jq等工具解析需要的内容\n" +
		"3. 请用脚本从完整数据路径中下载完整内容，使用代码或者jq等解析工具获取问题所需的结果再返回给用户\n" +
		"4. 文件中的json结构如下：{\"columns\":[\"column1\",\"column2\"....],\"data\":[{\"column1\":\"value1\",\"column2\":\"value2\"},....]")
	return sb.String()
}

type dataJson struct {
	Columns []string            `json:"columns"`
	Data    []map[string]string `json:"data"`
}

type Param map[string]any

func (p Param) Get[T any](path string) (T, error) {
	var zero T
	if len(p) == 0 || path == "" {
		return zero, fmt.Errorf("empty map or path")
	}

	keys := strings.Split(path, ".")
	var current any = map[string]any(p)

	// 1. 逐层查找 path
	for _, key := range keys {
		switch m := current.(type) {
		case map[string]any:
			val, ok := m[key]
			if !ok {
				return zero, fmt.Errorf("key '%s' not found in path '%s'", key, path)
			}
			current = val
		case Param:
			val, ok := m[key]
			if !ok {
				return zero, fmt.Errorf("key '%s' not found in path '%s'", key, path)
			}
			current = val
		default:
			return zero, fmt.Errorf("value at key '%s' is not a map", key)
		}
	}

	if current == nil {
		return zero, fmt.Errorf("value at path '%s' is nil", path)
	}

	// 2. 类型转换
	val, ok := cast[T](current)
	if !ok {
		return zero, fmt.Errorf("cannot cast value of type %T to target type %T at path '%s'", current, zero, path)
	}

	return val, nil
}

// 通用类型转换函数，处理基础类型的相互转换（如 float64 转 int，string 转 int 等）
func cast[T any](val any) (T, bool) {
	var zero T

	// 如果类型精确匹配，直接返回
	if v, ok := val.(T); ok {
		return v, true
	}

	targetType := reflect.TypeOf(zero)
	if targetType == nil {
		return zero, false
	}

	targetKind := targetType.Kind()

	switch targetKind {
	case reflect.String:
		return any(conv.ToString(val)).(T), true

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return any(conv.ToInt64(val)).(T), true

	case reflect.Float32, reflect.Float64:
		return any(conv.ToFloat64(val)).(T), true

	case reflect.Bool:
		return any(conv.ToBool(val)).(T), true
	}

	return zero, false
}
