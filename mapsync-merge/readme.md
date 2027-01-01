# mapsync-merge

Three-way merge for mapsync chunk-files (`base` -> `ours` / `theirs`), runs without the engine.

```sh
cd mapsync-merge && go build
```

## Merge directories

```sh
mapsync-merge dir <base> <ours> <theirs> <output>
```

The output directory has to be new or empty. Only `chunk_(x,y,z).zip` files are merged,
other files (for example from the data-backend) are ignored.

## Git merge-driver

In the repository that contains the map, `.gitattributes`:
```
chunk_*.zip merge=mapsync
```

Once per clone (with `mapsync-merge` in the `PATH`):
```sh
git config merge.mapsync.name "mapsync chunk merge"
git config merge.mapsync.driver "mapsync-merge driver %O %A %B %P"
git config merge.mapsync.recursive binary
```

Git only calls the driver for chunks that changed on both sides. Merges on the GitHub website don't use it.

## Rules

* node-name and param2 are merged as a unit
* metadata is merged per field and per inventory-list if both sides still have the same node
* timers follow the node, they never conflict
* light is only approximated, it has to be fixed ingame (for example with `//fixlight`)

## Conflicts

Conflicting nodes are taken from `ours`, everything else is merged. The affected nodes are written to
`chunk_(x,y,z).conflicts.json` next to the chunk: adjacent nodes are grouped, with world-positions
and the contents of all three sides. They can be resolved ingame, see the [mapsync readme](../readme.md#merging),
which also removes the file afterwards. Don't commit it.

Exit codes: `0` merged, `1` merged with conflicts, `2` error (the driver leaves `ours` unchanged).

## Limitations

* Multi-node structures (doors, beds) aren't known to the tool: if only a part of it conflicts,
  the result can contain half of it
* If one side deletes a chunk-file and the other one changes it, git reports the conflict without calling the driver
