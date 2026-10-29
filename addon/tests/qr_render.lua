-- Export the actual renderer's texture rectangles in physical screenshot pixels.
-- This is a synthetic UI fixture, not a game screenshot.
local directory = (arg[0]:match("^(.*[/\\])") or "")
local setup = assert(loadfile(directory .. "fixture.lua"))(directory)
local ns, state = setup(nil, function(s)
    s.screenWidth, s.screenHeight, s.uiScale = tonumber(arg[1]), tonumber(arg[2]), tonumber(arg[3])
end)
assert(ns.StartQRTest()); state:capture()
local frame
for _, candidate in ipairs(state.frames) do if candidate.name == "NeedSimQRFrame" then frame = candidate end end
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
local result = { payload = ns.QRStatus().payload, width = state.screenWidth, height = state.screenHeight,
    white = { x = left, y = top, width = edge, height = edge }, black = ns.Array() }
for _, texture in ipairs(frame.children) do
    if texture.layer == "BACKGROUND" then
        for index = 1, 4 do assert(texture.color[index] == 1, "Non-white/transparent background") end
    end
    if texture.layer == "ARTWORK" and texture:IsShown() then
        for index = 1, 3 do assert(texture.color[index] == 0, "Non-black QR module") end
        assert(texture.color[4] == 1, "Transparent QR module")
        result.black[#result.black + 1] = { x = left + pixel(texture.point[4] / unit),
            y = top + pixel(-texture.point[5] / unit), width = pixel(texture.width / unit),
            height = pixel(texture.height / unit) }
    end
end
io.write(ns.Encode(result), "\n")
