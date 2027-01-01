package main

import (
	"bytes"
	"encoding/json"
)

// kinds of conflicts
const (
	// both sides changed the node-name or param2
	conflictNode = "node"
	// both sides changed the same metadata-field or inventory-list
	conflictMeta = "meta"
	// one side replaced the node, the other one changed its metadata
	conflictNodeMeta = "node-meta"
)

// conflict is a node that can't be merged, "ours" is used in the result
type conflict struct {
	block, node int
	kind        string
	keys        []string
}

// pick is the basic three-way rule
func pick[T comparable](base, ours, theirs T) (result T, ok bool) {
	switch {
	case ours == theirs, theirs == base:
		return ours, true
	case ours == base:
		return theirs, true
	}
	return ours, false
}

func mergeRaw(prefix string, base, ours, theirs map[string]json.RawMessage) (map[string]json.RawMessage, []string) {
	all := map[string]bool{}
	for _, m := range []map[string]json.RawMessage{base, ours, theirs} {
		for k := range m {
			all[k] = true
		}
	}

	var conflicts []string
	result := map[string]json.RawMessage{}
	for _, k := range sortedKeys(all) {
		b, o, t := base[k], ours[k], theirs[k]
		// a raw value is never empty, nil means "not set"
		v := o
		if !bytes.Equal(o, t) && !bytes.Equal(t, b) {
			v = t
			if !bytes.Equal(o, b) {
				conflicts = append(conflicts, prefix+k)
			}
		}
		if v != nil {
			result[k] = v
		}
	}
	if len(result) == 0 {
		// empty tables are `null` in the files written by the engine
		result = nil
	}
	return result, conflicts
}

// mergeMeta merges per field and per inventory-list
func mergeMeta(base, ours, theirs *Meta) (*Meta, []string) {
	if ours.equal(theirs) || theirs.equal(base) {
		return ours, nil
	}
	if ours.equal(base) {
		return theirs, nil
	}

	none := &Meta{}
	if base == nil {
		base = none
	}
	if ours == nil {
		ours = none
	}
	if theirs == nil {
		theirs = none
	}
	fields, c1 := mergeRaw("fields.", base.Fields, ours.Fields, theirs.Fields)
	inventory, c2 := mergeRaw("inventory.", base.Inventory, ours.Inventory, theirs.Inventory)
	if len(fields)+len(inventory) == 0 {
		return nil, append(c1, c2...)
	}
	return &Meta{Fields: fields, Inventory: inventory}, append(c1, c2...)
}

type content struct {
	name   uint16
	param2 byte
}

func (b *Block) content(i int) content { return content{b.Name[i], b.Param2[i]} }

func setOrDelete[T any](m map[int]*T, i int, v *T) {
	if v == nil {
		delete(m, i)
	} else {
		m[i] = v
	}
}

// mergeNode merges a single node into `result`, which holds a copy of "ours"
func mergeNode(i int, base, ours, theirs, result *Block) (kind string, keys []string) {
	c, ok := pick(base.content(i), ours.content(i), theirs.content(i))
	if !ok {
		return conflictNode, nil
	}

	bMeta, oMeta, tMeta := base.Meta[i], ours.Meta[i], theirs.Meta[i]
	bTimer, oTimer, tTimer := base.Timers[i], ours.Timers[i], theirs.Timers[i]
	meta, timer := oMeta, oTimer

	if ours.Name[i] != theirs.Name[i] {
		// exactly one side replaced the node: its metadata and timer come along,
		// unless the other side changed the metadata of the replaced node
		if c.name == theirs.Name[i] {
			if !oMeta.equal(bMeta) {
				return conflictNodeMeta, nil
			}
			meta, timer = tMeta, tTimer
		} else if !tMeta.equal(bMeta) {
			return conflictNodeMeta, nil
		}
	} else {
		if base.Name[i] != ours.Name[i] {
			// both placed the same node, the metadata in the baseline belongs to another one
			bMeta, bTimer = nil, nil
		}
		if meta, keys = mergeMeta(bMeta, oMeta, tMeta); len(keys) > 0 {
			return conflictMeta, keys
		}
		if oTimer.equal(bTimer) {
			timer = tTimer
			if oTimer.equal(tTimer) {
				timer = oTimer
			}
		}
	}

	result.Name[i], result.Param2[i] = c.name, c.param2
	setOrDelete(result.Meta, i, meta)
	setOrDelete(result.Timers, i, timer)
	return "", nil
}

// mergeChunks does a three-way merge, conflicting nodes are taken from "ours".
// The baseline is nil if both sides added the chunk.
func mergeChunks(base, ours, theirs *Chunk) (*Chunk, []conflict) {
	if base == nil {
		base = newChunk()
	}
	result := newChunk()
	var conflicts []conflict

	for bi := range result.Blocks {
		b, o, t, r := base.Blocks[bi], ours.Blocks[bi], theirs.Blocks[bi], result.Blocks[bi]
		r.Name, r.Param1, r.Param2 = o.Name, o.Param1, o.Param2
		for i, m := range o.Meta {
			r.Meta[i] = m
		}
		for i, timer := range o.Timers {
			r.Timers[i] = timer
		}

		for i := 0; i < nodesPerBlock; i++ {
			// light is derived data and never conflicts, this is only an approximation
			r.Param1[i], _ = pick(b.Param1[i], o.Param1[i], t.Param1[i])

			if kind, keys := mergeNode(i, b, o, t, r); kind != "" {
				conflicts = append(conflicts, conflict{block: bi, node: i, kind: kind, keys: keys})
			}
		}
	}
	return result, conflicts
}
