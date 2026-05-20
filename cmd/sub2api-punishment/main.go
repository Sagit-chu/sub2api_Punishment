package main

import (
	"fmt"
	"os"

	"sub2api-punishment/internal/config"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sub2api-punishment <daemon|once|replay|list-failed>")
		os.Exit(2)
	}

	cfg, err := config.LoadFromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}

	fmt.Println(cfg.Usage())
}
