-- chatcommands to visit and resolve merge-conflicts

-- max number of nodes to mark with particles
local MAX_MARKERS = 200
local MARKER_INTERVAL = 2

-- playername => { index, conflict, mtime, waypoint }
local current = {}

local function pos_str(pos)
    return minetest.pos_to_string(pos)
end

local function describe(conflict)
    if conflict.deleted_in then
        return "chunk " .. pos_str(conflict.chunk_pos) .. " deleted in '" .. conflict.deleted_in ..
            "', changed on the other side"
    end
    local group = conflict.group
    return pos_str(group.min) .. " - " .. pos_str(group.max) .. ", " .. #group.nodes .. " node(s)"
end

local function clear_current(name)
    local ctx = current[name]
    current[name] = nil
    local player = minetest.get_player_by_name(name)
    if ctx and ctx.waypoint and player then
        player:hud_remove(ctx.waypoint)
    end
end

minetest.register_on_leaveplayer(function(player)
    current[player:get_player_name()] = nil
end)

-- mark the nodes of the current conflict
local function show_markers()
    for name, ctx in pairs(current) do
        local nodes = ctx.conflict.group and ctx.conflict.group.nodes or {}
        for i=1,math.min(#nodes, MAX_MARKERS) do
            minetest.add_particle({
                pos = nodes[i].pos,
                expirationtime = MARKER_INTERVAL,
                size = 12,
                glow = 14,
                texture = "mapsync_marker.png",
                playername = name
            })
        end
    end
    minetest.after(MARKER_INTERVAL, show_markers)
end
minetest.after(MARKER_INTERVAL, show_markers)

-- returns a position above the conflict with enough space for the player
local function find_teleport_pos(conflict)
    local pos
    if conflict.group then
        local min, max = conflict.group.min, conflict.group.max
        pos = { x = math.floor((min.x + max.x) / 2), y = max.y + 1, z = math.floor((min.z + max.z) / 2) }
    else
        pos = vector.multiply(conflict.chunk_pos, 80)
    end
    for y=pos.y,pos.y+20 do
        local p = { x=pos.x, y=y, z=pos.z }
        if minetest.get_node(p).name == "air" and minetest.get_node(vector.add(p, {x=0, y=1, z=0})).name == "air" then
            return p
        end
    end
    return pos
end

local function visit_conflict(name, index, conflict, count)
    minetest.chat_send_player(name, "Conflict " .. index .. "/" .. count .. ": " .. describe(conflict))
    clear_current(name)

    mapsync.prepare_conflict_chunk(conflict.chunk_pos, function(success, result)
        local player = minetest.get_player_by_name(name)
        if not player then
            return
        end
        if not success then
            minetest.chat_send_player(name, "Can't resolve this conflict: " .. result)
            return
        end
        if result then
            minetest.chat_send_player(name, "Reloaded chunk " .. pos_str(conflict.chunk_pos) .. " from the backend")
        end

        -- another visit might have finished in the meantime
        clear_current(name)
        local pos = find_teleport_pos(conflict)
        current[name] = {
            index = index,
            conflict = conflict,
            mtime = mapsync.get_backend_chunk_mtime(conflict.chunk_pos),
            waypoint = player:hud_add({
                [minetest.features.hud_def_type_field and "type" or "hud_elem_type"] = "waypoint",
                name = "Conflict " .. index .. "/" .. count,
                number = 0xFF0000,
                world_pos = conflict.group and conflict.group.nodes[1].pos or pos
            })
        }
        player:set_pos(pos)
        minetest.chat_send_player(name, conflict.deleted_in and
            "Use '/mapsync_resolve accept' to keep the chunk or '/mapsync_resolve delete' to delete it" or
            "Showing 'ours', switch with '/mapsync_resolve base|ours|theirs', save with '/mapsync_resolve accept'"
        )
    end)
end

minetest.register_chatcommand("mapsync_conflicts", {
    description = "lists all merge-conflicts",
    privs = { mapsync = true },
    func = function()
        local conflicts = mapsync.get_conflicts()
        local lines = { #conflicts .. " conflict(s)" }
        for i, conflict in ipairs(conflicts) do
            if i > 20 then
                table.insert(lines, "...")
                break
            end
            table.insert(lines, i .. ": " .. describe(conflict))
        end
        return true, table.concat(lines, "\n")
    end
})

minetest.register_chatcommand("mapsync_conflict", {
    description = "teleports to the next or the given merge-conflict",
    params = "[number]",
    privs = { mapsync = true },
    func = function(name, param)
        if not minetest.get_player_by_name(name) then
            return false, "Player not found"
        end
        local conflicts = mapsync.get_conflicts()
        if #conflicts == 0 then
            clear_current(name)
            return true, "No conflicts"
        end

        local index
        if param ~= "" then
            index = tonumber(param)
            if not index or not conflicts[index] then
                return false, "Invalid number, there are " .. #conflicts .. " conflict(s)"
            end
        else
            index = (current[name] and current[name].index or 0) + 1
            if index > #conflicts then
                index = 1
            end
        end
        visit_conflict(name, index, conflicts[index], #conflicts)
        return true
    end
})

minetest.register_chatcommand("mapsync_resolve", {
    description = "resolves the current merge-conflict: switch between the sides, " ..
        "accept the nodes as they are now or delete a chunk that was deleted on one side",
    params = "base|ours|theirs|accept|delete",
    privs = { mapsync = true },
    func = function(name, param)
        local ctx = current[name]
        if not ctx then
            return false, "Select a conflict with '/mapsync_conflict' first"
        end
        local conflict = ctx.conflict

        -- the file changes regularly with autosave, otherwise it was something else (another merge for example)
        if not mapsync.autosave and mapsync.get_backend_chunk_mtime(conflict.chunk_pos) ~= ctx.mtime then
            return false, "The chunk-file changed, select the conflict again with '/mapsync_conflict " ..
                ctx.index .. "'"
        end

        if param == "base" or param == "ours" or param == "theirs" then
            if not conflict.group then
                return false, "Only 'accept' (keep the chunk) or 'delete' are possible here"
            end
            local success, err_msg = mapsync.apply_conflict_side(conflict.group, param)
            if not success then
                return false, "Error: " .. err_msg
            end
            return true, "Showing '" .. param .. "', save with '/mapsync_resolve accept'"
        elseif param == "accept" or param == "delete" then
            local fn = param == "accept" and mapsync.accept_conflict or mapsync.delete_conflict_chunk
            local success, err_msg = fn(conflict)
            if not success then
                return false, "Error: " .. (err_msg or "<no message>")
            end
            clear_current(name)

            local remaining = mapsync.get_conflicts()
            if #remaining == 0 then
                return true, "Conflict resolved, no conflicts left"
            end
            -- same index: the resolved conflict is not in the list anymore
            local index = math.min(ctx.index, #remaining)
            visit_conflict(name, index, remaining[index], #remaining)
            return true, "Conflict resolved, " .. #remaining .. " left"
        end
        return false, "Invalid parameter, use one of: base, ours, theirs, accept, delete"
    end
})
