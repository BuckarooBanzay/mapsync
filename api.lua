
-- singleton
local backend_def

-- register the map backend, only one is supported
function mapsync.register_backend(name, def)
    if backend_def then
        error("[mapsync] backend '" .. backend_def.name ..
            "' is already registered, can't register '" .. name .. "'")
    end

    minetest.log("action", "[mapsync] registering backend '" .. name ..
        "' from mod: '" .. (minetest.get_current_modname() or "<nil>") .. "'")

    def.name = name
    backend_def = def
end

-- unregisters the map backend
function mapsync.unregister_backend()
    backend_def = nil
end

-- returns the backend if it covers the chunk, nil otherwise
function mapsync.get_backend(chunk_pos)
    if backend_def and (not backend_def.select or backend_def.select(chunk_pos)) then
        return backend_def
    end
end

-- singleton
local data_backend_def

function mapsync.register_data_backend(def)
    data_backend_def = def
end

function mapsync.get_data_backend()
    return data_backend_def
end