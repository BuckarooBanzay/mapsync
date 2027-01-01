
mtt.register("backend registration", function(callback)
    local path = minetest.get_worldpath() .. "/mymap"
    minetest.mkdir(path)

    local def = { path = path }
    mapsync.register_backend(def)
    assert(mapsync.get_backend() == def)

    assert(mapsync.save({x=0, y=0, z=0}))

    -- only one backend allowed
    assert(not pcall(mapsync.register_backend, { path = path }))
    assert(mapsync.get_backend() == def)

    mapsync.unregister_backend()
    assert(not mapsync.get_backend())

    -- saving without a backend fails
    local success, err_msg = mapsync.save({x=0, y=0, z=0})
    assert(not success)
    assert(err_msg)

    -- invalid definition
    assert(not pcall(mapsync.register_backend, "my-backend"))
    assert(not mapsync.get_backend())

    -- compat: old signature with a name
    mapsync.register_backend("my-backend", def)
    assert(mapsync.get_backend() == def)
    mapsync.unregister_backend()

    callback()
end)
