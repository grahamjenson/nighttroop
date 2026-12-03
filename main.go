package main

import (
	"fmt"
	"os"

	"nighttroop.t1d.nz/startup"
)

func main() {
	if err := startup.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
