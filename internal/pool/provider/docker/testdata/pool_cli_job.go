package main

import (
	"fmt"
	"os"
	"time"
)

const marker = "/tmp/pool-cli-job-started"

func main() {
	switch os.Args[1] {
	case "first":
		if err := os.WriteFile(marker, []byte("running"), 0o600); err != nil {
			panic(err)
		}
	case "check":
		if _, err := os.Stat(marker); err != nil {
			os.Exit(1)
		}
		return
	case "second":
		fmt.Println("second job finished")
		return
	}
	for {
		time.Sleep(time.Hour)
	}
}
