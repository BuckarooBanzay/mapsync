package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
)

// conflictFile is the content of the chunk_(x,y,z).conflicts.json file
type conflictFile struct {
	// chunk position, if it can be derived from the filename
	ChunkPos *Pos `json:"chunk_pos,omitempty"`
	// "ours" or "theirs" if that side deleted a chunk-file which the other side changed
	DeletedIn string          `json:"deleted_in,omitempty"`
	Groups    []conflictGroup `json:"groups,omitempty"`
}

// conflictGroup contains adjacent nodes, which most likely need the same decision
type conflictGroup struct {
	// bounds, world-positions if the chunk position is known, relative to the chunk otherwise
	Min   Pos             `json:"min"`
	Max   Pos             `json:"max"`
	Nodes []conflictEntry `json:"nodes"`
}

type conflictEntry struct {
	Pos    Pos      `json:"pos"`
	Kind   string   `json:"kind"`
	Keys   []string `json:"keys,omitempty"`
	Base   nodeJSON `json:"base"`
	Ours   nodeJSON `json:"ours"`
	Theirs nodeJSON `json:"theirs"`
}

type nodeJSON struct {
	Name   string `json:"name"`
	Param2 byte   `json:"param2"`
	Meta   *Meta  `json:"meta,omitempty"`
	Timer  *Timer `json:"timer,omitempty"`
}

var chunkFileRegex = regexp.MustCompile(`^chunk_\((-?\d+),(-?\d+),(-?\d+)\)\.zip$`)

// chunkPosFromPath returns nil if the filename isn't one of a chunk
func chunkPosFromPath(path string) *Pos {
	m := chunkFileRegex.FindStringSubmatch(filepath.Base(path))
	if m == nil {
		return nil
	}
	var c [3]int
	for i := range c {
		v, err := strconv.Atoi(m[i+1])
		if err != nil {
			return nil
		}
		c[i] = v
	}
	return &Pos{c[0], c[1], c[2]}
}

// conflictPath returns the path of the conflict-file that belongs to a chunk-file
func conflictPath(chunkPath string) string {
	return chunkPath[:len(chunkPath)-len(filepath.Ext(chunkPath))] + ".conflicts.json"
}

func (b *Block) nodeJSON(i int, names *Names) nodeJSON {
	return nodeJSON{
		Name:   names.names[b.Name[i]],
		Param2: b.Param2[i],
		Meta:   b.Meta[i],
		Timer:  b.Timers[i],
	}
}

// describeConflicts groups the conflicts (26-neighbourhood) and adds the contents of all sides
func describeConflicts(conflicts []conflict, base, ours, theirs *Chunk, names *Names, chunkPos *Pos) *conflictFile {
	if base == nil {
		base = newChunk()
	}
	origin := Pos{}
	if chunkPos != nil {
		// lowest node in the chunk
		origin = Pos{(chunkPos.X*5 - 2) * 16, (chunkPos.Y*5 - 2) * 16, (chunkPos.Z*5 - 2) * 16}
	}

	// world position => conflict, entries are removed when they are added to a group
	open := map[Pos]conflict{}
	order := make([]Pos, 0, len(conflicts))
	for _, c := range conflicts {
		bp, np := blockPos(c.block), nodePos(c.node)
		p := Pos{origin.X + bp.X*16 + np.X, origin.Y + bp.Y*16 + np.Y, origin.Z + bp.Z*16 + np.Z}
		open[p] = c
		order = append(order, p)
	}
	less := func(a, b Pos) bool {
		if a.Y != b.Y {
			return a.Y < b.Y
		}
		if a.Z != b.Z {
			return a.Z < b.Z
		}
		return a.X < b.X
	}
	sort.Slice(order, func(i, j int) bool { return less(order[i], order[j]) })

	cf := &conflictFile{ChunkPos: chunkPos}
	for _, start := range order {
		c, ok := open[start]
		if !ok {
			continue
		}
		delete(open, start)

		group := conflictGroup{Min: start, Max: start}
		type item struct {
			pos Pos
			c   conflict
		}
		queue := []item{{start, c}}
		for len(queue) > 0 {
			it := queue[0]
			queue = queue[1:]
			p := it.pos

			group.Min = Pos{min(group.Min.X, p.X), min(group.Min.Y, p.Y), min(group.Min.Z, p.Z)}
			group.Max = Pos{max(group.Max.X, p.X), max(group.Max.Y, p.Y), max(group.Max.Z, p.Z)}
			group.Nodes = append(group.Nodes, conflictEntry{
				Pos:    p,
				Kind:   it.c.kind,
				Keys:   it.c.keys,
				Base:   base.Blocks[it.c.block].nodeJSON(it.c.node, names),
				Ours:   ours.Blocks[it.c.block].nodeJSON(it.c.node, names),
				Theirs: theirs.Blocks[it.c.block].nodeJSON(it.c.node, names),
			})

			for dx := -1; dx <= 1; dx++ {
				for dy := -1; dy <= 1; dy++ {
					for dz := -1; dz <= 1; dz++ {
						n := Pos{p.X + dx, p.Y + dy, p.Z + dz}
						if nc, ok := open[n]; ok {
							delete(open, n)
							queue = append(queue, item{n, nc})
						}
					}
				}
			}
		}
		sort.Slice(group.Nodes, func(i, j int) bool { return less(group.Nodes[i].Pos, group.Nodes[j].Pos) })
		cf.Groups = append(cf.Groups, group)
	}
	return cf
}

func (cf *conflictFile) summary() string {
	if cf.DeletedIn != "" {
		return fmt.Sprintf("deleted in %q but changed on the other side, keeping the changed chunk", cf.DeletedIn)
	}
	count := 0
	for _, g := range cf.Groups {
		count += len(g.Nodes)
	}
	s := fmt.Sprintf("%d conflicting node(s) in %d group(s), using \"ours\" there:", count, len(cf.Groups))
	for i, g := range cf.Groups {
		if i == 10 {
			s += fmt.Sprintf("\n  ... and %d more", len(cf.Groups)-i)
			break
		}
		s += fmt.Sprintf("\n  %s - %s: %d node(s)", g.Min, g.Max, len(g.Nodes))
	}
	return s
}
