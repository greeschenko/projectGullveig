package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/mark3labs/mcp-go/server"

	"greeschenko/projectGullveig/internal/config"
	"greeschenko/projectGullveig/internal/mcpbridge"
	"greeschenko/projectGullveig/internal/mcpserver"
)

func main() {
	daemon := flag.String("daemon", config.DefaultDaemonURL, "gullveigd base URL")
	flag.Parse()

	s := mcpserver.New(mcpbridge.New(*daemon))

	if err := server.ServeStdio(s); err != nil {
		fmt.Fprintf(os.Stderr, "gullveig-mcp error: %v\n", err)
		os.Exit(1)
	}
}
