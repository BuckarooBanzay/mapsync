
mtt.register("backend selection", function(callback)
    local path = minetest.get_worldpath() .. "/mymap"
    minetest.mkdir(path)
    mapsync.register_backend("my-backend", {
        path = path,
        select = function(chunk_pos)
            return chunk_pos.y < 10 and chunk_pos.y > -10
        end
    })

    local backend_def = mapsync.get_backend({x=0, y=0, z=0})
    assert(backend_def.name == "my-backend")

    assert(mapsync.save({x=0, y=0, z=0}))

    backend_def = mapsync.get_backend({x=0, y=10, z=0})
    assert(not backend_def)

    -- saving outside of the selected region fails
    local success, err_msg = mapsync.save({x=0, y=10, z=0})
    assert(not success)
    assert(err_msg)

    -- only one backend allowed
    assert(not pcall(mapsync.register_backend, "other-backend", { path = path }))
    assert(mapsync.get_backend({x=0, y=0, z=0}).name == "my-backend")

    mapsync.unregister_backend()
    assert(not mapsync.get_backend({x=0, y=0, z=0}))
    callback()
end)