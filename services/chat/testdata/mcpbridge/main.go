// Command mcpbridge exposes H-Reader's PDF MCP server for tests.
package main

import (
	"context"
	"fmt"
	"os"

	"hreader/services/acp"
)

func main() {
	if err := acp.RunMCPBridge(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
