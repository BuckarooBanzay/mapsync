-- conflicts created by the `mapsync-merge` tool
-- the `chunk_(x,y,z).conflicts.json` files are the only state: accepted groups are removed from them
local global_env = ...

local sides = { base = true, ours = true, theirs = true }

local function get_conflict_path(chunk_pos)
    local backend_def = mapsync.get_backend()
    return backend_def.path .. "/chunk_" .. minetest.pos_to_string(chunk_pos) .. ".conflicts.json"
end

local function read_conflict_file(chunk_pos)
    local f = global_env.io.open(get_conflict_path(chunk_pos), "rb")
    if not f then
        return
    end
    local data = minetest.parse_json(f:read("*all"))
    f:close()
    return type(data) == "table" and data or nil
end

--- returns all unresolved conflicts of the backend
-- @return a list of { chunk_pos, group } or { chunk_pos, deleted_in } entries, in a stable order
function mapsync.get_conflicts()
    local backend_def = mapsync.get_backend()
    if not backend_def then
        return {}
    end

    local files = minetest.get_dir_list(backend_def.path, false)
    table.sort(files)

    local list = {}
    for _, filename in ipairs(files) do
        local pos_str = string.match(filename, "^chunk_(%(.+%))%.conflicts%.json$")
        local chunk_pos = pos_str and minetest.string_to_pos(pos_str)
        local data = chunk_pos and read_conflict_file(chunk_pos)
        if data then
            if data.deleted_in then
                table.insert(list, { chunk_pos = chunk_pos, deleted_in = data.deleted_in })
            end
            for _, group in ipairs(data.groups or {}) do
                table.insert(list, { chunk_pos = chunk_pos, group = group })
            end
        elseif chunk_pos then
            minetest.log("error", "[mapsync] invalid conflict-file: '" .. filename .. "'")
        end
    end
    return list
end

-- returns true if at least one mapblock of the chunk is loaded
local function is_chunk_loaded(chunk_pos)
    local min, max = mapsync.get_mapblock_bounds_from_chunk(chunk_pos)
    for x=min.x,max.x do
        for y=min.y,max.y do
            for z=min.z,max.z do
                if minetest.get_node_or_nil({ x=x*16, y=y*16, z=z*16 }) then
                    return true
                end
            end
        end
    end
    return false
end

-- Deletes the chunk and verifies it: some engine versions (5.18.1 for example) can't delete mapblocks
-- that aren't written to the database yet, they stay in memory. Retries until the engine has saved them.
-- callback: function(success)
local function delete_chunk_verified(chunk_pos, callback, attempts)
    attempts = attempts or 15
    mapsync.delete_chunk(chunk_pos)
    if not is_chunk_loaded(chunk_pos) then
        callback(true)
    elseif attempts > 1 then
        minetest.after(1, delete_chunk_verified, chunk_pos, callback, attempts - 1)
    else
        callback(false)
    end
end

--- makes sure that the world contains the current chunk-file, reloads the chunk if it doesn't.
-- Saving exports the whole chunk, an outdated one in the world would overwrite the merged file.
-- @param callback called with (true, reloaded) or (false, err_msg)
function mapsync.prepare_conflict_chunk(chunk_pos, callback)
    local backend_def = mapsync.get_backend()
    local manifest = backend_def and mapsync.get_manifest(mapsync.get_chunk_zip_path(backend_def.path, chunk_pos))
    if not manifest then
        return callback(false, "chunk-file not readable")
    end

    -- unknown nodes are loaded as air and would be lost after saving
    for nodename in pairs(manifest.node_mapping) do
        if not minetest.registered_nodes[nodename] then
            return callback(false, "the chunk contains the unknown node '" .. nodename .. "', is a mod missing?")
        end
    end

    local function emerge(reloaded)
        mapsync.emerge_chunk(chunk_pos, function()
            if mapsync.get_world_chunk_mtime(chunk_pos) ~= manifest.mtime then
                return callback(false, "chunk could not be loaded")
            end
            callback(true, reloaded)
        end)
    end

    if mapsync.get_world_chunk_mtime(chunk_pos) == manifest.mtime then
        return emerge(false)
    end

    delete_chunk_verified(chunk_pos, function(success)
        if not success then
            return callback(false, "the outdated chunk could not be removed from the world, try again later")
        end
        emerge(true)
    end)
end

--- places the nodes of a conflict-group as they are on the given side, can be called repeatedly.
-- @param group the group from `mapsync.get_conflicts`
-- @param side "base", "ours" or "theirs"
-- @return success, err_msg
function mapsync.apply_conflict_side(group, side)
    assert(sides[side], "invalid side")

    for _, entry in ipairs(group.nodes) do
        if not minetest.registered_nodes[entry[side].name] then
            return false, "unknown node: '" .. entry[side].name .. "'"
        end
    end

    -- write without node-callbacks, they could change the neighbours or the metadata
    local manip = minetest.get_voxel_manip()
    local e1, e2 = manip:read_from_map(group.min, group.max)
    local area = VoxelArea:new({MinEdge=e1, MaxEdge=e2})
    local node_data = manip:get_data()
    local param2 = manip:get_param2_data()

    for _, entry in ipairs(group.nodes) do
        local i = area:indexp(entry.pos)
        node_data[i] = minetest.get_content_id(entry[side].name)
        param2[i] = entry[side].param2
    end

    manip:set_data(node_data)
    manip:set_param2_data(param2)
    manip:write_to_map(true)

    for _, entry in ipairs(group.nodes) do
        -- removes the existing metadata if there is none on this side
        minetest.get_meta(entry.pos):from_table(entry[side].meta)

        local timer = minetest.get_node_timer(entry.pos)
        if entry[side].timer then
            timer:set(entry[side].timer.timeout, entry[side].timer.elapsed)
        else
            timer:stop()
        end
    end

    mapsync.mark_changed(group.min, group.max)
    return true
end

local function remove_conflict_file(chunk_pos)
    return global_env.os.remove(get_conflict_path(chunk_pos))
end

--- accepts the current state of the world for a conflict: saves the chunk and removes the conflict.
-- The chunk has to be prepared with `mapsync.prepare_conflict_chunk` before.
-- @param conflict the entry from `mapsync.get_conflicts`
-- @return success, err_msg
function mapsync.accept_conflict(conflict)
    local chunk_pos = conflict.chunk_pos
    if conflict.deleted_in then
        -- the changed chunk is already in place
        return remove_conflict_file(chunk_pos)
    end

    -- find the group again, the file might have changed
    local data = read_conflict_file(chunk_pos)
    local index
    for i, group in ipairs(data and data.groups or {}) do
        if mapsync.deep_compare(group, conflict.group) then
            index = i
            break
        end
    end
    if not index then
        return false, "conflict not found, it might be resolved already"
    end

    -- the light of merged chunks is only an approximation
    local mb_pos1, mb_pos2 = mapsync.get_mapblock_bounds_from_chunk(chunk_pos)
    local pos1 = mapsync.get_node_bounds_from_mapblock(mb_pos1)
    local _, pos2 = mapsync.get_node_bounds_from_mapblock(mb_pos2)
    minetest.fix_light(pos1, pos2)

    local success, err_msg = mapsync.save(chunk_pos)
    if not success then
        return false, err_msg
    end
    -- the world is in sync with the new file, no need to reload it
    mapsync.storage:set_int(minetest.pos_to_string(chunk_pos), mapsync.get_backend_chunk_mtime(chunk_pos))

    table.remove(data.groups, index)
    if #data.groups == 0 then
        return remove_conflict_file(chunk_pos)
    end

    local f
    f, err_msg = global_env.io.open(get_conflict_path(chunk_pos), "wb")
    if not f then
        return false, err_msg
    end
    f:write(minetest.write_json(data, true))
    f:close()
    return true
end

--- deletes a chunk-file which was deleted on one side and changed on the other
-- @return success, err_msg
function mapsync.delete_conflict_chunk(conflict)
    if not conflict.deleted_in then
        return false, "the chunk was not deleted on any side"
    end

    local backend_def = mapsync.get_backend()
    local success, err_msg = global_env.os.remove(mapsync.get_chunk_zip_path(backend_def.path, conflict.chunk_pos))
    if not success then
        return false, err_msg
    end
    delete_chunk_verified(conflict.chunk_pos, function(deleted)
        if not deleted then
            minetest.log("warning", "[mapsync] could not remove chunk " ..
                minetest.pos_to_string(conflict.chunk_pos) .. " from the world")
        end
    end)
    return remove_conflict_file(conflict.chunk_pos)
end
