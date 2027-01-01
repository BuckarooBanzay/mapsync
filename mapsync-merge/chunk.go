package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"
)

const (
	// highest supported `mapsync_version` in the manifest
	supportedVersion = 1

	nodesPerBlock  = 16 * 16 * 16
	blocksPerChunk = 5 * 5 * 5
	// bytes per mapblock in mapdata.bin: node-id (2), param1, param2
	bytesPerBlock = nodesPerBlock * 4
)

// Pos is a position, serialized the same way the engine does
type Pos struct {
	X int `json:"x"`
	Y int `json:"y"`
	Z int `json:"z"`
}

func (p Pos) String() string { return fmt.Sprintf("(%d,%d,%d)", p.X, p.Y, p.Z) }

var posRegex = regexp.MustCompile(`^\((-?\d+),(-?\d+),(-?\d+)\)$`)

// parsePos parses the "(x,y,z)" format and checks the coordinates against [0,limit)
func parsePos(s string, limit int) (Pos, error) {
	m := posRegex.FindStringSubmatch(s)
	if m == nil {
		return Pos{}, fmt.Errorf("invalid position: %q", s)
	}
	var c [3]int
	for i := range c {
		v, err := strconv.Atoi(m[i+1])
		if err != nil || v < 0 || v >= limit {
			return Pos{}, fmt.Errorf("position out of range: %q", s)
		}
		c[i] = v
	}
	return Pos{c[0], c[1], c[2]}, nil
}

// node index in a mapblock, mapsync iterates in z,x,y order
func nodeIndex(p Pos) int { return p.Z*256 + p.X*16 + p.Y }
func nodePos(i int) Pos   { return Pos{X: i / 16 % 16, Y: i % 16, Z: i / 256} }

// mapblock index in a chunk, mapsync iterates in x,y,z order
func blockIndex(p Pos) int { return p.X*25 + p.Y*5 + p.Z }
func blockPos(i int) Pos   { return Pos{X: i / 25, Y: i / 5 % 5, Z: i % 5} }

// Names maps node-names to ids which are comparable across chunks, "air" is always 0
type Names struct {
	ids   map[string]uint16
	names []string
}

func NewNames() *Names {
	return &Names{ids: map[string]uint16{"air": 0}, names: []string{"air"}}
}

func (n *Names) ID(name string) (uint16, error) {
	if id, ok := n.ids[name]; ok {
		return id, nil
	}
	if len(n.names) > math.MaxUint16 {
		return 0, fmt.Errorf("too many different node-names")
	}
	id := uint16(len(n.names))
	n.ids[name] = id
	n.names = append(n.names, name)
	return id, nil
}

// Meta is the metadata of a single node. The values are kept as raw json,
// so that everything that isn't merged passes through unchanged.
type Meta struct {
	Fields    map[string]json.RawMessage `json:"fields"`
	Inventory map[string]json.RawMessage `json:"inventory"`
}

func equalRaw(a, b map[string]json.RawMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || !bytes.Equal(v, w) {
			return false
		}
	}
	return true
}

func (m *Meta) equal(o *Meta) bool {
	if m == nil || o == nil {
		return m == o
	}
	return equalRaw(m.Fields, o.Fields) && equalRaw(m.Inventory, o.Inventory)
}

// Timer is a running node-timer
type Timer struct {
	Timeout float64 `json:"timeout"`
	Elapsed float64 `json:"elapsed"`
}

// equal ignores the elapsed time, it differs on every save
func (t *Timer) equal(o *Timer) bool {
	if t == nil || o == nil {
		return t == o
	}
	return t.Timeout == o.Timeout
}

// Block is a single mapblock
type Block struct {
	Name   [nodesPerBlock]uint16
	Param1 [nodesPerBlock]byte
	Param2 [nodesPerBlock]byte
	Meta   map[int]*Meta
	Timers map[int]*Timer
}

// newBlock creates an air-only mapblock, this is what blocks missing in the file stand for
func newBlock() *Block {
	b := &Block{Meta: map[int]*Meta{}, Timers: map[int]*Timer{}}
	for i := range b.Param1 {
		b.Param1[i] = 15
	}
	return b
}

// empty uses the same criteria as the mod: blocks with changed light are not empty
func (b *Block) empty() bool {
	if len(b.Meta) > 0 || len(b.Timers) > 0 {
		return false
	}
	for i := range b.Name {
		if b.Name[i] != 0 || b.Param1[i] != 15 {
			return false
		}
	}
	return true
}

// Chunk is the parsed content of a chunk_(x,y,z).zip file
type Chunk struct {
	Mtime  int64
	Blocks [blocksPerChunk]*Block
}

func newChunk() *Chunk {
	c := &Chunk{}
	for i := range c.Blocks {
		c.Blocks[i] = newBlock()
	}
	return c
}

// sameContent compares everything except the light, mtime and elapsed timers
func (c *Chunk) sameContent(o *Chunk) bool {
	for i, a := range c.Blocks {
		b := o.Blocks[i]
		if a.Name != b.Name || a.Param2 != b.Param2 || len(a.Meta) != len(b.Meta) || len(a.Timers) != len(b.Timers) {
			return false
		}
		for k, m := range a.Meta {
			if !m.equal(b.Meta[k]) {
				return false
			}
		}
		for k, t := range a.Timers {
			if !t.equal(b.Timers[k]) {
				return false
			}
		}
	}
	return true
}

// numbers are floats: jsoncpp writes lua numbers as "46.0"
type manifestJSON struct {
	NodeMapping map[string]float64 `json:"node_mapping"`
	Mtime       float64            `json:"mtime"`
	BlockPos    []struct {
		X, Y, Z float64
	} `json:"block_pos"`
	Version float64 `json:"mapsync_version"`
}

type blockMetaJSON struct {
	Meta   map[string]*Meta  `json:"meta,omitempty"`
	Timers map[string]*Timer `json:"timers,omitempty"`
}

func compactRaw(m map[string]json.RawMessage) error {
	for k, v := range m {
		var buf bytes.Buffer
		if err := json.Compact(&buf, v); err != nil {
			return err
		}
		m[k] = buf.Bytes()
	}
	return nil
}

func readEntry(z *zip.Reader, name string) ([]byte, error) {
	f, err := z.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func parseChunk(data []byte, names *Names) (*Chunk, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}

	raw, err := readEntry(z, "manifest.json")
	if err != nil {
		return nil, err
	}
	var manifest manifestJSON
	if err = json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("manifest.json: %w", err)
	}
	if manifest.Version > supportedVersion {
		return nil, fmt.Errorf("unsupported mapsync version: %v", manifest.Version)
	}

	raw, err = readEntry(z, "metadata.json")
	if err != nil {
		return nil, err
	}
	var metadata map[string]*blockMetaJSON
	if err = json.Unmarshal(raw, &metadata); err != nil {
		return nil, fmt.Errorf("metadata.json: %w", err)
	}

	mapdata, err := readEntry(z, "mapdata.bin")
	if err != nil {
		return nil, err
	}
	count := len(manifest.BlockPos)
	if len(mapdata) != count*bytesPerBlock {
		return nil, fmt.Errorf("mapdata.bin: expected %d bytes, got %d", count*bytesPerBlock, len(mapdata))
	}

	// file node-id -> common id
	mapping := map[uint16]uint16{}
	for name, id := range manifest.NodeMapping {
		if id < 0 || id > math.MaxUint16 || id != math.Trunc(id) {
			return nil, fmt.Errorf("invalid node-id %v for %q", id, name)
		}
		if mapping[uint16(id)], err = names.ID(name); err != nil {
			return nil, err
		}
	}

	chunk := newChunk()
	chunk.Mtime = int64(manifest.Mtime)

	seen := map[string]bool{}
	for n, bp := range manifest.BlockPos {
		p := Pos{int(bp.X), int(bp.Y), int(bp.Z)}
		if _, err = parsePos(p.String(), 5); err != nil {
			return nil, fmt.Errorf("block_pos: %w", err)
		}
		if seen[p.String()] {
			return nil, fmt.Errorf("duplicate mapblock: %s", p)
		}
		seen[p.String()] = true
		block := chunk.Blocks[blockIndex(p)]

		for i := 0; i < nodesPerBlock; i++ {
			fileID := binary.LittleEndian.Uint16(mapdata[(n*nodesPerBlock+i)*2:])
			id, ok := mapping[fileID]
			if !ok {
				return nil, fmt.Errorf("node-id %d is not in the node_mapping", fileID)
			}
			block.Name[i] = id
			block.Param1[i] = mapdata[count*nodesPerBlock*2+n*nodesPerBlock+i]
			if id != 0 {
				// param2 has no meaning on air
				block.Param2[i] = mapdata[count*nodesPerBlock*3+n*nodesPerBlock+i]
			}
		}
	}

	for blockStr, bm := range metadata {
		bp, err := parsePos(blockStr, 5)
		if err != nil {
			return nil, fmt.Errorf("metadata.json: %w", err)
		}
		if bm == nil {
			continue
		}
		block := chunk.Blocks[blockIndex(bp)]
		for posStr, meta := range bm.Meta {
			p, err := parsePos(posStr, 16)
			if err != nil {
				return nil, fmt.Errorf("metadata.json: %w", err)
			}
			if meta == nil || len(meta.Fields)+len(meta.Inventory) == 0 {
				continue
			}
			if err = compactRaw(meta.Fields); err != nil {
				return nil, err
			}
			if err = compactRaw(meta.Inventory); err != nil {
				return nil, err
			}
			block.Meta[nodeIndex(p)] = meta
		}
		for posStr, timer := range bm.Timers {
			p, err := parsePos(posStr, 16)
			if err != nil {
				return nil, fmt.Errorf("metadata.json: %w", err)
			}
			if timer != nil {
				block.Timers[nodeIndex(p)] = timer
			}
		}
	}

	return chunk, nil
}

// marshalRaw encodes without html-escaping, to leave the metadata untouched
func marshalRaw(v any, indent string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	err := enc.Encode(v)
	return buf.Bytes(), err
}

// encode creates the zip-file contents
func (c *Chunk) encode(names *Names) ([]byte, error) {
	var indices []int
	for i, b := range c.Blocks {
		if !b.empty() {
			indices = append(indices, i)
		}
	}
	if len(indices) == 0 {
		// same as in the mod: an emptied chunk consists of a single air-only mapblock
		indices = []int{0}
	}

	count := len(indices)
	mapdata := make([]byte, count*bytesPerBlock)
	metadata := map[string]*blockMetaJSON{}
	used := map[uint16]bool{}
	positions := make([]Pos, 0, count)

	for n, bi := range indices {
		b := c.Blocks[bi]
		positions = append(positions, blockPos(bi))
		for i := 0; i < nodesPerBlock; i++ {
			used[b.Name[i]] = true
			binary.LittleEndian.PutUint16(mapdata[(n*nodesPerBlock+i)*2:], b.Name[i])
		}
		copy(mapdata[(count*2+n)*nodesPerBlock:], b.Param1[:])
		copy(mapdata[(count*3+n)*nodesPerBlock:], b.Param2[:])

		if len(b.Meta)+len(b.Timers) > 0 {
			bm := &blockMetaJSON{Meta: map[string]*Meta{}, Timers: map[string]*Timer{}}
			for i, m := range b.Meta {
				bm.Meta[nodePos(i).String()] = m
			}
			for i, t := range b.Timers {
				bm.Timers[nodePos(i).String()] = t
			}
			metadata[blockPos(bi).String()] = bm
		}
	}

	mapping := map[string]uint16{}
	for id := range used {
		mapping[names.names[id]] = id
	}

	metadataJSON, err := marshalRaw(metadata, "")
	if err != nil {
		return nil, err
	}
	manifest, err := marshalRaw(map[string]any{
		"node_mapping":    mapping,
		"mtime":           c.Mtime,
		"block_pos":       positions,
		"mapsync_version": supportedVersion,
	}, "")
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, e := range []struct {
		name string
		data []byte
	}{
		{"mapdata.bin", mapdata},
		{"metadata.json", metadataJSON},
		{"manifest.json", manifest},
	} {
		w, err := z.CreateHeader(&zip.FileHeader{
			Name: e.name, Method: zip.Deflate, Modified: time.Unix(c.Mtime, 0).UTC(),
		})
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(e.data); err != nil {
			return nil, err
		}
	}
	if err = z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// writeFile replaces the file atomically
func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mapsync-merge-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
