-- Real addon encoding/capture callbacks with synthetic APIs and renderer.
-- Emit compact texture rectangles for independent Go/Pillow JPG rasterization.
local directory = (arg[0]:match("^(.*[/\\])") or "")
local setup = assert(loadfile(directory .. "fixture.lua"))(directory)
local ns, state = setup(nil, function(s)
    s.screenWidth, s.screenHeight, s.uiScale = 1280, 720, 0.9
end)
state:reference()
assert(ns.StartExport("14624"))
io.write(ns.Encode({ kind = "snapshot", json = ns.lastExport.json }), "\n")
local native = Screenshot
Screenshot = function()
    native()
    local frame
    for _, item in ipairs(state.frames) do if item.name == "NeedSimQRFrame" then frame = item end end
    assert(frame and frame:IsShown())
    local unit = 768 / state.screenHeight / state.uiScale
    local function pixel(value)
        local rounded = math.floor(value + 0.5)
        assert(math.abs(value - rounded) < 0.000001, "Non-integer pixel geometry")
        return rounded
    end
    local left, bottom = pixel(frame.point[4] / unit), pixel(frame.point[5] / unit)
    local edge = pixel(frame.width / unit)
    local top = state.screenHeight - bottom - edge
    local result = { kind = "frame", payload = ns.QRStatus().payload,
        width = state.screenWidth, height = state.screenHeight,
        white = ns.Array({left, top, edge, edge}), black = ns.Array() }
    for _, texture in ipairs(frame.children) do
        if texture.layer == "ARTWORK" and texture:IsShown() then
            for index = 1, 3 do assert(texture.color[index] == 0) end
            assert(texture.color[4] == 1)
            result.black[#result.black + 1] = ns.Array({ left + pixel(texture.point[4] / unit),
                top + pixel(-texture.point[5] / unit), pixel(texture.width / unit), pixel(texture.height / unit) })
        end
    end
    io.write(ns.Encode(result), "\n")
end
assert(ns.StartTransfer())
local updates, maxResumes = 0, 0
while ns.TransferBusy() do
    updates = updates + 1; assert(updates < 60000, "Unbounded transfer")
    state:update(0.02)
    maxResumes = math.max(maxResumes, ns.TransferStatus().resumes)
    if ns.QRStatus().state == "waiting" then state:emit("SCREENSHOT_SUCCEEDED") end
end
assert(ns.TransferStatus().state == "captured", ns.TransferStatus().reason)
assert(state.cvars.screenshotFormat == "tga" and state.cvars.screenshotQuality == "3")
io.write(ns.Encode({ kind = "done", frames = #state.screenshots, updates = updates, max_resumes = maxResumes }), "\n")
