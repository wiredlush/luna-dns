package main

import (
	"log"
	"os"
	"runtime"

	"github.com/wiredlush/luna-dns/pkg/web"
)

func main() {
	if runtime.GOOS == "linux" && os.Getenv("GOMAXPROCS") == "" && runtime.GOMAXPROCS(0) > 3 {
		runtime.GOMAXPROCS(3)
	}
	if err := web.Run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}
