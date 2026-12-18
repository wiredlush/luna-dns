package main

import (
	"log"
	"os"

	"github.com/wiredlush/luna-dns/pkg/web"
)

func main() {
	if err := web.Run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}
