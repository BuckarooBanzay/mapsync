
-- singleton
local backend_def, backend_modname

-- register the map backend, only one is supported
function mapsync.register_backend(def, legacy_def)
    -- compat: old signature was `register_backend(name, def)`
    def = legacy_def or def
    assert(type(def) == "table", "[mapsync] backend definition must be a table")

    local modname = minetest.get_current_modname() or "<nil>"
    if backend_def then
        error("[mapsync] a backend is already registered by mod '" .. backend_modname ..
            "', can't register another one from mod '" .. modname .. "'")
    end

    minetest.log("action", "[mapsync] registering backend from mod: '" .. modname .. "'")
    backend_def = def
    backend_modname = modname
end

-- unregisters the map backend
function mapsync.unregister_backend()
    backend_def = nil
    backend_modname = nil
end

-- returns the registered backend or nil
function mapsync.get_backend()
    return backend_def
end

-- singleton
local data_backend_def

function mapsync.register_data_backend(def)
    data_backend_def = def
end

function mapsync.get_data_backend()
    return data_backend_def
end