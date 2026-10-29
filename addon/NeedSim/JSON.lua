local _, NS = ...
local array = {}

function NS.Array(values)
    return setmetatable(values or {}, array)
end

local function quote(value)
    -- Escaping pipes also prevents WoW's copy EditBox from interpreting item
    -- hyperlinks as UI markup. JSON decoding restores the exact original link.
    return '"' .. value:gsub('[%z\1-\31\\"|]', function(character)
        return string.format("\\u%04x", string.byte(character))
    end) .. '"'
end

-- Only the v1 contract's strings, booleans, integers, objects, and explicit
-- arrays are needed. In particular, an empty Lua table must not turn [] into {}.
function NS.Encode(value)
    local active = {}
    local function encode(current, depth)
        if depth > 32 then error("JSON nesting limit exceeded") end
        local kind = type(current)
        if kind == "string" then return quote(current) end
        if kind == "boolean" then return current and "true" or "false" end
        if kind == "number" and NS.Integer(current, -9007199254740991, 9007199254740991) then
            return string.format("%.0f", current)
        end
        if kind ~= "table" then error("Unsupported JSON value: " .. kind) end
        if active[current] then error("JSON cycle") end
        active[current] = true
        local parts = {}
        if getmetatable(current) == array then
            local count = #current
            for key in pairs(current) do
                if not NS.Integer(key, 1, count) then error("Sparse JSON array") end
            end
            for index = 1, count do parts[index] = encode(current[index], depth + 1) end
            active[current] = nil
            return "[" .. table.concat(parts, ",") .. "]"
        end
        local keys = {}
        for key in pairs(current) do
            if type(key) ~= "string" then error("JSON object keys must be strings") end
            keys[#keys + 1] = key
        end
        table.sort(keys)
        for index, key in ipairs(keys) do parts[index] = quote(key) .. ":" .. encode(current[key], depth + 1) end
        active[current] = nil
        return "{" .. table.concat(parts, ",") .. "}"
    end
    local encoded = encode(value, 0)
    if #encoded > NS.MAX_BYTES then error("Export exceeds the 256 KiB contract limit") end
    return encoded
end
