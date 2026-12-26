package levels_test

import (
	"fmt"

	"github.com/grahamjenson/nighttroop/modules/levels"
)

const diskYAML = `
disk:
  description: How full the disk is
  measure: The used part of the disk, from 0 to 1
  traits:
    warn: Tell the operator
    read_only: Refuse each write
  levels:
    - name: ok
    - name: high
      at: 0.8
      traits: [warn]
    - name: full
      over: 0.95
      traits: [warn, read_only]
`

func Example() {
	disk := levels.MustLoad([]byte(diskYAML))["disk"]

	level := disk.Level(0.9)
	fmt.Println(level, disk.Has(level, "warn"), disk.Has(level, "read_only"))
	fmt.Println(disk.With("warn"), disk.Start("full"))
	// Output:
	// high true false
	// [high full] 0.95
}
