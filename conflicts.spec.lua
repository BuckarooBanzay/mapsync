
-- creates a backend with a saved chunk and a conflict-file
local function setup(name, chunk_pos, conflict_data, callback)
    local path = minetest.get_worldpath() .. "/" .. name
    minetest.mkdir(path)
    mapsync.emerge_chunk(chunk_pos, function()
        mapsync.register_backend({ path = path })
        local pos = mapsync.get_node_bounds_from_mapblock(mapsync.get_mapblock_bounds_from_chunk(chunk_pos))
        minetest.set_node(pos, { name = "default:mese" })
        assert(mapsync.save(chunk_pos))

        local filename = path .. "/chunk_" .. minetest.pos_to_string(chunk_pos) .. ".conflicts.json"
        local f = assert(io.open(filename, "w"))
        f:write(minetest.write_json(conflict_data(pos)))
        f:close()
        callback(pos, path)
    end)
end

local function group(pos)
    return {
        min = pos,
        max = pos,
        nodes = {{
            pos = pos,
            kind = "node",
            base = { name = "default:stone", param2 = 0 },
            ours = { name = "default:mese", param2 = 0 },
            theirs = {
                name = "default:chest",
                param2 = 2,
                meta = { fields = { x = "1" }, inventory = { main = {"default:dirt 5", ""} } },
                timer = { timeout = 100, elapsed = 10 }
            }
        }}
    }
end

-- with a timeout that is longer than the map save-interval, see `delete_chunk_verified`
mtt.register("resolve conflicts", { timeout = 30, func = function(callback)
    local chunk_pos = { x=0, y=21, z=0 }
    setup("conflicts", chunk_pos, function(pos)
        return { chunk_pos = chunk_pos, groups = { group(pos), group(vector.add(pos, 5)) } }
    end, function(pos, path)
        local zip_path = mapsync.get_chunk_zip_path(path, chunk_pos)
        local conflicts = mapsync.get_conflicts()
        assert(#conflicts == 2)
        assert(vector.equals(conflicts[1].chunk_pos, chunk_pos))

        -- an outdated world gets reloaded
        minetest.set_node(pos, { name = "default:dirt" })
        -- in a mapblock that isn't in the chunk-file
        local stale_pos = vector.add(pos, 40)
        minetest.set_node(stale_pos, { name = "default:dirt" })
        mapsync.prepare_conflict_chunk(chunk_pos, function(success, reloaded)
            assert(success, reloaded)
            assert(reloaded)
            assert(minetest.get_node(pos).name == "default:mese")
            assert(minetest.get_node(stale_pos).name == "air")

            -- switch sides
            assert(mapsync.apply_conflict_side(conflicts[1].group, "theirs"))
            local node = minetest.get_node(pos)
            assert(node.name == "default:chest")
            assert(node.param2 == 2)
            assert(minetest.get_meta(pos):get_string("x") == "1")
            assert(minetest.get_meta(pos):get_inventory():get_stack("main", 1):to_string() == "default:dirt 5")
            assert(minetest.get_node_timer(pos):get_timeout() == 100)

            assert(mapsync.apply_conflict_side(conflicts[1].group, "base"))
            assert(minetest.get_node(pos).name == "default:stone")
            assert(next(minetest.get_meta(pos):to_table().fields) == nil)
            assert(not minetest.get_node_timer(pos):is_started())

            -- accept the first one
            assert(mapsync.apply_conflict_side(conflicts[1].group, "theirs"))
            assert(mapsync.accept_conflict(conflicts[1]))
            local manifest = mapsync.get_manifest(zip_path)
            assert(manifest.node_mapping["default:chest"])
            assert(not manifest.node_mapping["default:mese"])
            assert(mapsync.get_world_chunk_mtime(chunk_pos) == manifest.mtime)
            assert(#mapsync.get_conflicts() == 1)
            -- already resolved
            assert(not mapsync.accept_conflict(conflicts[1]))

            -- unknown nodes are refused
            local broken = group(pos)
            broken.nodes[1].theirs.name = "unknown:node"
            assert(not mapsync.apply_conflict_side(broken, "theirs"))
            assert(minetest.get_node(pos).name == "default:chest")

            -- accept the last one with the current state of the world
            assert(mapsync.accept_conflict(mapsync.get_conflicts()[1]))
            assert(#mapsync.get_conflicts() == 0)
            assert(#minetest.get_dir_list(path, false) == 1)

            mapsync.unregister_backend()
            callback()
        end)
    end)
end })

mtt.register("resolve deleted chunk", function(callback)
    local chunk_pos = { x=0, y=22, z=0 }
    setup("conflicts_deleted", chunk_pos, function()
        return { chunk_pos = chunk_pos, deleted_in = "ours" }
    end, function(_, path)
        local conflicts = mapsync.get_conflicts()
        assert(#conflicts == 1)
        assert(conflicts[1].deleted_in == "ours")
        assert(mapsync.delete_conflict_chunk(conflicts[1]))
        assert(#minetest.get_dir_list(path, false) == 0)

        mapsync.unregister_backend()
        callback()
    end)
end)
