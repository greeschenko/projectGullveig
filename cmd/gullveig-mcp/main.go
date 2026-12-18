package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/mark3labs/mcp-go/server"

	"greeschenko/projectGullveig/internal/config"
	"greeschenko/projectGullveig/internal/mcpbridge"
	"greeschenko/projectGullveig/internal/mcpserver"
)

func main() {
	daemon := flag.String("daemon", config.DefaultDaemonURL, "gullveigd base URL")
	agent := flag.String("agent", "mcp-agent", "agent identity recorded in traces")
	session := flag.String("session", "", "agent session id (default: generated)")
	token := flag.String("token", "", "optional daemon bearer token")
	flag.Parse()
	if *session == "" {
		*session = fmt.Sprintf("mcp-%d", time.Now().Unix())
	}

	client := mcpbridge.New(*daemon)
	client.SetToken(*token)
	s := mcpserver.NewWithOptions(client, mcpserver.Options{Agent: *agent, Session: *session})

	if err := server.ServeStdio(s); err != nil {
		fmt.Fprintf(os.Stderr, "gullveig-mcp error: %v\n", err)
		os.Exit(1)
	}
}
