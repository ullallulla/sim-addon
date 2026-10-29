local _, NS = ...

NS.FRAME_BYTES, NS.MAX_FRAMES, NS.MAX_TRANSFER_BYTES = 384, 256, 384 * 256
local alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
function NS.Base64URL(data)
    local output = {}
    for index = 1, #data, 3 do
        local a, b, c = data:byte(index, index + 2)
        local n = a * 65536 + (b or 0) * 256 + (c or 0)
        local count = c and 4 or (b and 3 or 2)
        for part = 1, count do
            local value = math.floor(n / 2 ^ (24 - part * 6)) % 64
            output[#output + 1] = alphabet:sub(value + 1, value + 1)
        end
    end
    return table.concat(output)
end

-- SHA-256 (FIPS 180-4). Portable arithmetic keeps Lua 5.1/WoW independent of
-- bit library return signatures. Inputs are bounded transport strings. A work
-- callback yields after each 64-byte compression block when called in a task.
local floor, MOD = math.floor, 4294967296
local unpack = unpack or table.unpack
local xorNibble = {}
for a = 0, 15 do
    xorNibble[a] = {}
    for b = 0, 15 do
        local x, y, result, place = a, b, 0, 1
        for _ = 1, 4 do
            if x % 2 ~= y % 2 then result = result + place end
            x, y, place = floor(x / 2), floor(y / 2), place * 2
        end
        xorNibble[a][b] = result
    end
end
local function xor(a, b)
    local result, place = 0, 1
    for _ = 1, 8 do
        result = result + xorNibble[a % 16][b % 16] * place
        a, b, place = floor(a / 16), floor(b / 16), place * 16
    end
    return result
end
local function xor3(a, b, c) return xor(xor(a, b), c) end
local function band(a, b) return (a + b - xor(a, b)) / 2 end
local function rotate(a, n) return floor(a / 2 ^ n) + a % 2 ^ n * 2 ^ (32 - n) end
local K = {
    0x428a2f98,0x71374491,0xb5c0fbcf,0xe9b5dba5,0x3956c25b,0x59f111f1,0x923f82a4,0xab1c5ed5,
    0xd807aa98,0x12835b01,0x243185be,0x550c7dc3,0x72be5d74,0x80deb1fe,0x9bdc06a7,0xc19bf174,
    0xe49b69c1,0xefbe4786,0x0fc19dc6,0x240ca1cc,0x2de92c6f,0x4a7484aa,0x5cb0a9dc,0x76f988da,
    0x983e5152,0xa831c66d,0xb00327c8,0xbf597fc7,0xc6e00bf3,0xd5a79147,0x06ca6351,0x14292967,
    0x27b70a85,0x2e1b2138,0x4d2c6dfc,0x53380d13,0x650a7354,0x766a0abb,0x81c2c92e,0x92722c85,
    0xa2bfe8a1,0xa81a664b,0xc24b8b70,0xc76c51a3,0xd192e819,0xd6990624,0xf40e3585,0x106aa070,
    0x19a4c116,0x1e376c08,0x2748774c,0x34b0bcb5,0x391c0cb3,0x4ed8aa4a,0x5b9cca4f,0x682e6ff3,
    0x748f82ee,0x78a5636f,0x84c87814,0x8cc70208,0x90befffa,0xa4506ceb,0xbef9a3f7,0xc67178f2,
}
function NS.SHA256(data, work)
    assert(type(data) == "string" and #data <= NS.MAX_BYTES, "SHA-256 input exceeds bound")
    local bits, suffix = #data * 8, {}
    for shift = 7, 0, -1 do suffix[#suffix + 1] = string.char(floor(bits / 256 ^ shift) % 256) end
    data = data .. "\128" .. string.rep("\0", (55 - #data) % 64) .. table.concat(suffix)
    local H = {0x6a09e667,0xbb67ae85,0x3c6ef372,0xa54ff53a,0x510e527f,0x9b05688c,0x1f83d9ab,0x5be0cd19}
    for offset = 1, #data, 64 do
        local W = {}
        for index = 1, 16 do
            local a,b,c,d = data:byte(offset + (index - 1) * 4, offset + index * 4 - 1)
            W[index] = ((a * 256 + b) * 256 + c) * 256 + d
        end
        for index = 17, 64 do
            local x, y = W[index - 15], W[index - 2]
            W[index] = (W[index - 16] + xor3(rotate(x,7), rotate(x,18), floor(x/8))
                + W[index - 7] + xor3(rotate(y,17), rotate(y,19), floor(y/1024))) % MOD
        end
        local a,b,c,d,e,f,g,h = unpack(H)
        for index = 1, 64 do
            local choice = xor(band(e, f), band(MOD - 1 - e, g))
            local majority = xor3(band(a,b), band(a,c), band(b,c))
            local t1 = (h + xor3(rotate(e,6), rotate(e,11), rotate(e,25)) + choice + K[index] + W[index]) % MOD
            local t2 = (xor3(rotate(a,2), rotate(a,13), rotate(a,22)) + majority) % MOD
            h,g,f,e,d,c,b,a = g,f,e,(d+t1)%MOD,c,b,a,(t1+t2)%MOD
        end
        for index, value in ipairs({a,b,c,d,e,f,g,h}) do H[index] = (H[index] + value) % MOD end
        if work then work() end
    end
    local output = {}
    for index, value in ipairs(H) do output[index] = string.format("%08x", value) end
    return table.concat(output)
end

function NS.MakeTransfer(json, identity, work)
    assert(type(json) == "string" and #json > 0 and #json <= NS.MAX_TRANSFER_BYTES, "snapshot exceeds 96 KiB QR limit")
    assert(NS.Identifier(identity.session_id) and NS.Identifier(identity.request_id), "invalid transfer identity")
    local transfer = { json = json, session_id = identity.session_id, request_id = identity.request_id,
        digest = NS.SHA256(json, work), count = math.ceil(#json / NS.FRAME_BYTES) }
    return transfer
end

function NS.TransferFrame(transfer, index)
    assert(NS.Integer(index, 1, transfer.count), "invalid frame index")
    local first = (index - 1) * NS.FRAME_BYTES + 1
    local payload = table.concat({ "NEEDSIM", "FRAME", "1", NS.Base64URL(transfer.session_id),
        NS.Base64URL(transfer.request_id), tostring(index), tostring(transfer.count), tostring(#transfer.json),
        transfer.digest, NS.Base64URL(transfer.json:sub(first, first + NS.FRAME_BYTES - 1)) }, ":")
    assert(#payload <= 1024, "QR frame exceeds text limit")
    return payload
end
