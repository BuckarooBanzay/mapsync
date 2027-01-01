package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// mergeFiles merges the contents of chunk-files. Base, ours or theirs are empty if the file doesn't exist.
// The returned data is nil if the merged chunk-file shouldn't exist, the conflict-file is nil without conflicts.
func mergeFiles(baseData, oursData, theirsData []byte, chunkPos *Pos) ([]byte, *conflictFile, error) {
	names := NewNames()
	parse := func(side string, data []byte) (*Chunk, error) {
		if len(data) == 0 {
			return nil, nil
		}
		c, err := parseChunk(data, names)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", side, err)
		}
		return c, nil
	}
	base, err := parse("base", baseData)
	if err != nil {
		return nil, nil, err
	}
	ours, err := parse("ours", oursData)
	if err != nil {
		return nil, nil, err
	}
	theirs, err := parse("theirs", theirsData)
	if err != nil {
		return nil, nil, err
	}

	if ours == nil || theirs == nil {
		// the chunk-file is missing on at least one side
		remaining, data, deletedIn := ours, oursData, "theirs"
		if ours == nil {
			remaining, data, deletedIn = theirs, theirsData, "ours"
		}
		switch {
		case remaining == nil:
			return nil, nil, nil
		case base == nil:
			// added on one side
			return data, nil, nil
		case remaining.sameContent(base):
			// deleted on one side, unchanged on the other
			return nil, nil, nil
		}
		return data, &conflictFile{ChunkPos: chunkPos, DeletedIn: deletedIn}, nil
	}

	merged, conflicts := mergeChunks(base, ours, theirs)
	var cf *conflictFile
	if len(conflicts) > 0 {
		cf = describeConflicts(conflicts, base, ours, theirs, names, chunkPos)
	}

	// Keep an existing file if possible. Worlds only update a chunk if its mtime increases, so the file has to be
	// newer than the other side, or else worlds that already loaded that one would never see the result.
	if merged.sameContent(ours) && (ours.Mtime > theirs.Mtime || ours.Mtime == theirs.Mtime && ours.sameContent(theirs)) {
		return oursData, cf, nil
	}
	if merged.sameContent(theirs) && theirs.Mtime > ours.Mtime {
		return theirsData, cf, nil
	}

	merged.Mtime = max(time.Now().Unix(), ours.Mtime+1, theirs.Mtime+1)
	data, err := merged.encode(names)
	return data, cf, err
}

// readOptional returns nil if the file doesn't exist
func readOptional(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// writeConflicts writes the conflict-file or removes an outdated one
func writeConflicts(path string, cf *conflictFile) error {
	if cf == nil {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	data, err := marshalRaw(cf, "  ")
	if err != nil {
		return err
	}
	return writeFile(path, data)
}

// mergeDriver implements the git merge-driver: the result replaces the "ours" file,
// `path` is the name of the chunk-file in the working tree
func mergeDriver(base, ours, theirs, path string) (conflicts bool, err error) {
	var data [3][]byte
	for i, p := range []string{base, ours, theirs} {
		// git provides an empty baseline file if both sides added the chunk
		if data[i], err = os.ReadFile(p); err != nil {
			return false, err
		}
	}
	if len(data[1]) == 0 || len(data[2]) == 0 {
		return false, fmt.Errorf("empty chunk-file")
	}
	result, cf, err := mergeFiles(data[0], data[1], data[2], chunkPosFromPath(path))
	if err != nil {
		return false, err
	}
	if err = writeFile(ours, result); err != nil {
		return false, err
	}
	if err = writeConflicts(conflictPath(path), cf); err != nil {
		return false, err
	}
	if cf != nil {
		fmt.Fprintf(os.Stderr, "%s: %s\n", path, cf.summary())
	}
	return cf != nil, nil
}

// mergeDirs merges all chunks of three directories into a new one
func mergeDirs(base, ours, theirs, out string) (conflicts bool, err error) {
	files := map[string]bool{}
	for _, dir := range []string{base, ours, theirs} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false, err
		}
		for _, e := range entries {
			if chunkPosFromPath(e.Name()) != nil {
				files[e.Name()] = true
			}
		}
	}
	if len(files) == 0 {
		return false, fmt.Errorf("no chunk-files found")
	}

	if err = os.MkdirAll(out, 0o755); err != nil {
		return false, err
	}
	existing, err := os.ReadDir(out)
	if err != nil {
		return false, err
	}
	if len(existing) > 0 {
		return false, fmt.Errorf("output directory %q is not empty", out)
	}

	written, conflicting := 0, 0
	for _, name := range sortedKeys(files) {
		var data [3][]byte
		for i, dir := range []string{base, ours, theirs} {
			path := filepath.Join(dir, name)
			if data[i], err = readOptional(path); err != nil {
				return false, err
			}
			if data[i] != nil && len(data[i]) == 0 {
				return false, fmt.Errorf("%s: empty file", path)
			}
		}
		result, cf, err := mergeFiles(data[0], data[1], data[2], chunkPosFromPath(name))
		if err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
		if result != nil {
			if err = writeFile(filepath.Join(out, name), result); err != nil {
				return false, err
			}
			written++
		}
		if cf != nil {
			if err = writeConflicts(filepath.Join(out, conflictPath(name)), cf); err != nil {
				return false, err
			}
			conflicting++
			fmt.Fprintf(os.Stderr, "%s: %s\n", name, cf.summary())
		}
	}
	fmt.Printf("%d chunk(s) written, %d with conflicts\n", written, conflicting)
	return conflicting > 0, nil
}
