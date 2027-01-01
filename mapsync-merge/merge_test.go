package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const chunkName = "chunk_(0,0,0).zip"

// node-position used in most tests
var testPos = Pos{1, 2, 3}

type builder struct {
	t     *testing.T
	names *Names
	c     *Chunk
}

// build creates chunk-file contents, every call uses its own node-ids
func build(t *testing.T, mtime int64, fn func(b *builder)) []byte {
	t.Helper()
	b := &builder{t: t, names: NewNames(), c: newChunk()}
	b.c.Mtime = mtime
	fn(b)
	data, err := b.c.encode(b.names)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (b *builder) node(p Pos, name string, param2 byte) {
	id, err := b.names.ID(name)
	if err != nil {
		b.t.Fatal(err)
	}
	b.c.Blocks[0].Name[nodeIndex(p)] = id
	b.c.Blocks[0].Param2[nodeIndex(p)] = param2
}

func (b *builder) meta(p Pos, js string) {
	m := &Meta{}
	if err := json.Unmarshal([]byte(js), m); err != nil {
		b.t.Fatal(err)
	}
	b.c.Blocks[0].Meta[nodeIndex(p)] = m
}

func (b *builder) timer(p Pos, timeout, elapsed float64) {
	b.c.Blocks[0].Timers[nodeIndex(p)] = &Timer{timeout, elapsed}
}

func merge(t *testing.T, base, ours, theirs []byte) (*Chunk, *Names, *conflictFile) {
	t.Helper()
	data, cf, err := mergeFiles(base, ours, theirs, &Pos{})
	if err != nil {
		t.Fatal(err)
	}
	names := NewNames()
	c, err := parseChunk(data, names)
	if err != nil {
		t.Fatal(err)
	}
	return c, names, cf
}

func TestMergeNode(t *testing.T) {
	type fn = func(b *builder)
	node := func(name string, param2 byte) fn {
		return func(b *builder) { b.node(testPos, name, param2) }
	}
	chest := func(meta string) fn {
		return func(b *builder) {
			b.node(testPos, "chest", 0)
			b.meta(testPos, meta)
		}
	}
	timer := func(timeout, elapsed float64) fn {
		return func(b *builder) {
			b.node(testPos, "furnace", 0)
			b.timer(testPos, timeout, elapsed)
		}
	}
	a := `{"fields":{"a":"1","b":"1"},"inventory":{"main":["x 1"]}}`

	for _, tc := range []struct {
		name               string
		base, ours, theirs fn
		expected           fn
		conflict           string
		keys               string
	}{
		{"unchanged", node("stone", 1), node("stone", 1), node("stone", 1), node("stone", 1), "", ""},
		{"ours changed", node("stone", 1), node("dirt", 2), node("stone", 1), node("dirt", 2), "", ""},
		{"theirs changed", node("stone", 1), node("stone", 1), node("dirt", 2), node("dirt", 2), "", ""},
		{"same change", node("stone", 1), node("dirt", 2), node("dirt", 2), node("dirt", 2), "", ""},
		{"theirs removed", node("stone", 1), node("stone", 1), node("air", 0), node("air", 0), "", ""},
		{"both changed", node("stone", 1), node("dirt", 2), node("sand", 2), node("dirt", 2), conflictNode, ""},
		{"param2 and name", node("stone", 1), node("stone", 2), node("sand", 1), node("stone", 2), conflictNode, ""},
		{"removed and changed", node("stone", 1), node("air", 0), node("sand", 1), node("air", 0), conflictNode, ""},
		{"param2 on air", node("air", 0), node("air", 5), node("air", 7), node("air", 0), "", ""},

		{"different fields", chest(a),
			chest(`{"fields":{"a":"2","b":"1"},"inventory":{"main":["x 1"]}}`),
			chest(`{"fields":{"a":"1","c":"1"},"inventory":{"main":["x 2"]}}`),
			chest(`{"fields":{"a":"2","c":"1"},"inventory":{"main":["x 2"]}}`), "", ""},
		{"same field", chest(a),
			chest(`{"fields":{"a":"2","b":"1"},"inventory":{"main":["x 2"]}}`),
			chest(`{"fields":{"a":"3","b":"2"},"inventory":{"main":["x 3"]}}`),
			chest(`{"fields":{"a":"2","b":"1"},"inventory":{"main":["x 2"]}}`),
			conflictMeta, "fields.a inventory.main"},
		{"meta added", node("chest", 0), node("chest", 0), chest(a), chest(a), "", ""},
		{"meta removed", chest(a), chest(a), node("chest", 0), node("chest", 0), "", ""},
		{"node with meta replaced", chest(a), chest(a), node("stone", 0), node("stone", 0), "", ""},
		{"theirs replaced, ours changed meta", chest(a), chest(`{"fields":{"a":"2"},"inventory":null}`),
			node("stone", 0), chest(`{"fields":{"a":"2"},"inventory":null}`), conflictNodeMeta, ""},
		{"ours replaced, theirs changed meta", chest(a), node("stone", 0),
			chest(`{"fields":{"a":"2"},"inventory":null}`), node("stone", 0), conflictNodeMeta, ""},

		{"elapsed timer", timer(5, 0), timer(5, 1), timer(5, 2), timer(5, 1), "", ""},
		{"theirs changed timer", timer(5, 0), timer(5, 1), timer(6, 2), timer(6, 2), "", ""},
		{"ours changed timer", timer(5, 0), timer(7, 1), timer(5, 2), timer(7, 1), "", ""},
		{"timer stopped", timer(5, 0), timer(5, 1), node("furnace", 0), node("furnace", 0), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// more nodes on one side, so that the node-ids are different
			ours := build(t, 100, func(b *builder) {
				b.node(Pos{15, 15, 15}, "filler", 0)
				tc.ours(b)
			})
			base := build(t, 100, func(b *builder) {
				tc.base(b)
				b.node(Pos{15, 15, 15}, "filler", 0)
			})
			theirs := build(t, 100, func(b *builder) {
				b.node(Pos{0, 0, 0}, "added", 0)
				b.node(Pos{15, 15, 15}, "filler", 0)
				tc.theirs(b)
			})

			result, names, cf := merge(t, base, ours, theirs)

			exp, err := parseChunk(build(t, 0, func(b *builder) {
				b.node(Pos{0, 0, 0}, "added", 0)
				b.node(Pos{15, 15, 15}, "filler", 0)
				tc.expected(b)
			}), names)
			if err != nil {
				t.Fatal(err)
			}
			if !result.sameContent(exp) {
				i := nodeIndex(testPos)
				t.Errorf("unexpected result: %+v", result.Blocks[0].nodeJSON(i, names))
			}
			if result.Mtime <= 100 {
				t.Errorf("mtime not increased: %d", result.Mtime)
			}

			if tc.conflict == "" {
				if cf != nil {
					t.Fatalf("unexpected conflict: %+v", cf)
				}
				return
			}
			if cf == nil || len(cf.Groups) != 1 || len(cf.Groups[0].Nodes) != 1 {
				t.Fatalf("expected one conflict, got: %+v", cf)
			}
			n := cf.Groups[0].Nodes[0]
			if n.Kind != tc.conflict || strings.Join(n.Keys, " ") != tc.keys {
				t.Errorf("unexpected conflict: %+v", n)
			}
			// lowest node of chunk (0,0,0) is at -32
			if n.Pos != (Pos{-31, -30, -29}) {
				t.Errorf("unexpected position: %s", n.Pos)
			}
		})
	}
}

func TestBothAdded(t *testing.T) {
	ours := build(t, 1, func(b *builder) { b.node(Pos{0, 0, 0}, "a", 0); b.node(testPos, "a", 0) })
	theirs := build(t, 1, func(b *builder) { b.node(Pos{5, 0, 0}, "b", 0); b.node(testPos, "b", 0) })
	c, names, cf := merge(t, nil, ours, theirs)
	if cf == nil || len(cf.Groups) != 1 || cf.Groups[0].Nodes[0].Base.Name != "air" {
		t.Fatalf("unexpected conflicts: %+v", cf)
	}
	for p, name := range map[Pos]string{{0, 0, 0}: "a", {5, 0, 0}: "b", testPos: "a"} {
		if n := c.Blocks[0].nodeJSON(nodeIndex(p), names).Name; n != name {
			t.Errorf("%s: expected %s, got %s", p, name, n)
		}
	}
}

func TestConflictGroups(t *testing.T) {
	side := func(name string) []byte {
		return build(t, 1, func(b *builder) {
			b.node(Pos{1, 1, 1}, name, 0)
			b.node(Pos{2, 2, 2}, name, 0)
			b.node(Pos{9, 1, 1}, name, 0)
		})
	}
	_, _, cf := merge(t, side("base"), side("ours"), side("theirs"))
	if len(cf.Groups) != 2 {
		t.Fatalf("expected 2 groups, got %+v", cf.Groups)
	}
	g := cf.Groups[0]
	if len(g.Nodes) != 2 || g.Min != (Pos{-31, -31, -31}) || g.Max != (Pos{-30, -30, -30}) {
		t.Errorf("unexpected group: %+v", g)
	}
}

func TestEmptiedChunk(t *testing.T) {
	full := build(t, 1, func(b *builder) { b.node(testPos, "a", 0) })
	empty := build(t, 2, func(*builder) {})
	data, cf, err := mergeFiles(full, full, empty, nil)
	if err != nil || cf != nil || !bytes.Equal(data, empty) {
		t.Errorf("expected the emptied chunk: %v %v", cf, err)
	}
	changed := build(t, 2, func(b *builder) { b.node(testPos, "b", 0) })
	if _, cf, err = mergeFiles(full, changed, empty, nil); err != nil || cf == nil {
		t.Errorf("expected a conflict: %v", err)
	}
}

// the raw metadata has to survive, including characters go escapes by default and invalid utf-8
func TestMetadataUntouched(t *testing.T) {
	raw := "{\"fields\":{\"f\":\"<a>&\\u001b\xff\"},\"inventory\":null}"
	data := build(t, 1, func(b *builder) { b.node(testPos, "a", 0); b.meta(testPos, raw) })
	c, err := parseChunk(data, NewNames())
	if err != nil {
		t.Fatal(err)
	}
	if v := string(c.Blocks[0].Meta[nodeIndex(testPos)].Fields["f"]); v != "\"<a>&\\u001b\xff\"" {
		t.Errorf("metadata changed: %q", v)
	}
}

func TestInvalidFiles(t *testing.T) {
	ok := build(t, 1, func(b *builder) { b.node(testPos, "a", 0) })
	if _, _, err := mergeFiles(ok, ok, ok[:len(ok)/2], nil); err == nil || !strings.HasPrefix(err.Error(), "theirs:") {
		t.Errorf("unexpected error: %v", err)
	}
}

func write(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMergeDirs(t *testing.T) {
	tmp := t.TempDir()
	b, o, th, out := tmp+"/b", tmp+"/o", tmp+"/t", tmp+"/out"
	v := func(name string) []byte { return build(t, 1, func(b *builder) { b.node(testPos, name, 0) }) }
	const added, deleted, delmod = "chunk_(1,0,0).zip", "chunk_(2,0,0).zip", "chunk_(-3,0,0).zip"

	write(t, b, chunkName, v("a"))
	write(t, o, chunkName, v("a"))
	write(t, th, chunkName, v("b"))
	write(t, th, added, v("a"))
	write(t, b, deleted, v("a"))
	write(t, o, deleted, v("a"))
	write(t, b, delmod, v("a"))
	write(t, th, delmod, v("b"))

	conflicts, err := mergeDirs(b, o, th, out)
	if err != nil || !conflicts {
		t.Fatal(conflicts, err)
	}
	entries, _ := os.ReadDir(out)
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if s := strings.Join(got, " "); s != "chunk_(-3,0,0).conflicts.json "+delmod+" "+chunkName+" "+added {
		t.Errorf("unexpected files: %s", s)
	}
	if _, err = mergeDirs(b, o, th, out); err == nil {
		t.Error("expected an error for a non-empty output directory")
	}
}

// runs real git merges with the compiled binary as merge-driver
func TestGitDriver(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "mapsync-merge")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	repo := filepath.Join(tmp, "repo")
	mapDir := filepath.Join(repo, "map")
	if err := os.MkdirAll(mapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) error {
		cmd := exec.Command("git", append([]string{"-c", "user.name=test", "-c", "user.email=test@localhost",
			"-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		t.Logf("git %v: %s", args, out)
		return err
	}
	must := func(args ...string) {
		t.Helper()
		if err := git(args...); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(msg string, fn func(b *builder)) {
		t.Helper()
		write(t, mapDir, chunkName, build(t, 1, fn))
		must("add", ".")
		must("commit", "-m", msg)
	}

	must("init", "-b", "main")
	must("config", "merge.mapsync.driver", "'"+bin+"' driver %O %A %B %P")
	must("config", "merge.mapsync.recursive", "binary")
	write(t, repo, ".gitattributes", []byte("chunk_*.zip merge=mapsync\n"))
	commit("base", func(b *builder) { b.node(testPos, "a", 0) })
	must("branch", "clean")
	must("branch", "conflicting")
	commit("ours", func(b *builder) { b.node(testPos, "b", 0) })
	must("checkout", "clean")
	commit("clean", func(b *builder) { b.node(testPos, "a", 0); b.node(Pos{9, 9, 9}, "c", 0) })
	must("checkout", "conflicting")
	commit("conflicting", func(b *builder) { b.node(testPos, "d", 0) })
	must("checkout", "main")

	check := func() {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(mapDir, chunkName))
		if err != nil {
			t.Fatal(err)
		}
		names := NewNames()
		c, err := parseChunk(data, names)
		if err != nil {
			t.Fatal(err)
		}
		if n := c.Blocks[0].nodeJSON(nodeIndex(testPos), names).Name; n != "b" {
			t.Errorf("expected b, got %s", n)
		}
		if n := c.Blocks[0].nodeJSON(nodeIndex(Pos{9, 9, 9}), names).Name; n != "c" {
			t.Errorf("expected c, got %s", n)
		}
	}
	conflictFile := filepath.Join(mapDir, "chunk_(0,0,0).conflicts.json")

	must("merge", "--no-edit", "clean")
	check()
	if _, err := os.Stat(conflictFile); err == nil {
		t.Error("unexpected conflict-file")
	}
	if git("merge", "--no-edit", "conflicting") == nil {
		t.Error("expected a failed merge")
	}
	check()
	if _, err := os.Stat(conflictFile); err != nil {
		t.Error(err)
	}
}
