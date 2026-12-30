package main

import (
	"fmt"
	"os"

	"hookd/internal/cli"
)

func main() {
	if err := cli.Run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, colorRed("error: ")+err.Error())
		os.Exit(1)
	}
}

func colorRed(s string) string {
	if os.Getenv("NO_COLOR") != "" {
		return s
	}
	return "\033[31m" + s + "\033[0m"
}
