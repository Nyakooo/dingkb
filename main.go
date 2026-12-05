package main

import (
	"fmt"
	"os"
)

func main() {
	var err error
	if len(os.Args) == 1 {
		err = tui()
	} else {
		switch os.Args[1] {
		case "web":
			err = runWeb()
		case "start":
			err = startWorker()
		case "stop":
			err = commandWorker("stop")
		case "status":
			err = printStatus()
		case "sync":
			err = commandWorker("sync")
		case "_worker":
			err = worker()
		default:
			err = fmt.Errorf("用法: dingkb [start|status|stop|sync|web]")
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}
