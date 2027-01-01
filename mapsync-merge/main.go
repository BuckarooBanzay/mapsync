// mapsync-merge does three-way merges of mapsync chunk-files
package main

import (
	"fmt"
	"os"
)

const usage = `usage:
  mapsync-merge dir <base> <ours> <theirs> <output>
      merge three map-directories into a new one

  mapsync-merge driver <base> <ours> <theirs> <path>
      git merge-driver (%O %A %B %P), the result is written to <ours>

Conflicting nodes are taken from "ours" and described in a
"chunk_(x,y,z).conflicts.json" file next to the chunk.

exit codes: 0 = merged, 1 = merged with conflicts, 2 = error
`

func main() {
	if len(os.Args) != 6 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}

	var conflicts bool
	var err error
	a := os.Args[2:]
	switch os.Args[1] {
	case "dir":
		conflicts, err = mergeDirs(a[0], a[1], a[2], a[3])
	case "driver":
		conflicts, err = mergeDriver(a[0], a[1], a[2], a[3])
		if err != nil {
			err = fmt.Errorf("%s: %w", a[3], err)
		}
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "mapsync-merge:", err)
		os.Exit(2)
	}
	if conflicts {
		os.Exit(1)
	}
}
