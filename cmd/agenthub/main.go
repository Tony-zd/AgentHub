// Command agenthub 是 AgentHub CLI 入口。
package main

import (
	"os"

	"agenthub.dev/agenthub/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
