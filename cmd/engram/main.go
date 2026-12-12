package main

import (
	"context"
	"os"

	"engram/internal/cli"
)

func main() {
	prog := "engram"
	if len(os.Args) > 0 && os.Args[0] != "" {
		prog = os.Args[0]
	}

	code := cli.Run(context.Background(), cli.RunConfig{
		Prog:   prog,
		Args:   os.Args[1:],
		Getenv: os.Getenv,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	})
	os.Exit(code)
}
