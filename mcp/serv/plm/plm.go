package plm

import "github.com/kinwyb/buibuiCodex/mcp/serv"

func InitTool() {
	serv.RegisterTool(knitProcessList())
	serv.RegisterTool(knitProcessInfo())
	serv.RegisterTool(sewProcessList())
	serv.RegisterTool(sewProcessInfo())
}
