local _, NS = ...

NS.SLOTS = {
    { "head", 1 }, { "neck", 2 }, { "shoulder", 3 }, { "shirt", 4 }, { "chest", 5 },
    { "waist", 6 }, { "legs", 7 }, { "feet", 8 }, { "wrist", 9 }, { "hands", 10 },
    { "finger1", 11 }, { "finger2", 12 }, { "trinket1", 13 }, { "trinket2", 14 },
    { "back", 15 }, { "main_hand", 16 }, { "off_hand", 17 }, { "ranged", 18 }, { "tabard", 19 },
}

local classes = { WARRIOR = true, PALADIN = true, HUNTER = true, ROGUE = true,
    PRIEST = true, SHAMAN = true, MAGE = true, WARLOCK = true, DRUID = true }

function NS.CandidateSource(text)
    text = (text or ""):match("^%s*(.-)%s*$")
    if text == "" then return { slot = "chest" } end
    if text:match("^%d+$") then
        local id = tonumber(text)
        if NS.Integer(id, 1) then return { id = id } end
    else
        local item = NS.ParseItem(text)
        if item then return { id = item.id, link = text } end
    end
    return nil, "Use an item ID, item: string, or full item hyperlink. Omit it to test the equipped chest."
end

function NS.Collect(source, identity)
    local missing, unsupported = NS.Array(), NS.Array()
    local seenMissing, seenUnsupported, loads = {}, {}, {}
    local retry = false
    local function miss(path)
        if not seenMissing[path] then missing[#missing + 1], seenMissing[path] = path, true end
    end
    local function unsupport(reason)
        if not seenUnsupported[reason] then
            unsupported[#unsupported + 1], seenUnsupported[reason] = reason, true
        end
    end
    local function read(name, ...)
        local values, reason = NS.Call(name, ...)
        if not values then unsupport(reason) end
        return values
    end
    local function pending(id)
        retry = true
        if id and not loads[id] then
            loads[id] = true
            read("C_Item.RequestLoadItemDataByID", id)
        end
    end
    local function unavailable(path, reason, id, canRetry)
        miss(path)
        if canRetry then pending(id) end
        return { status = "unavailable", reason = reason }
    end

    local client, supported, clientReason = NS.Client()
    if not supported then unsupport(clientReason or "unrecognized_forever_client") end
    for _, key in ipairs({ "version", "build", "interface" }) do
        if client[key] == nil then miss("client." .. key) end
    end
    if not NS.Resolve("issecretvalue") then unsupport("api_missing:issecretvalue") end
    local character = {
        equipment = {}, talents = NS.Array(), professions = NS.Array(), weapon_skills = NS.Array(),
    }
    local guid = read("UnitGUID", "player")
    if guid and NS.Identifier(guid[1]) then character.id = guid[1] else miss("character.id") end
    local class = read("UnitClass", "player")
    if class and classes[class[2]] then character.class = class[2] else miss("character.class") end
    local race = read("UnitRace", "player")
    if race and NS.Integer(race[3], 1) then character.race_id = race[3] else miss("character.race_id") end
    local faction = read("UnitFactionGroup", "player")
    if faction and (faction[1] == "Alliance" or faction[1] == "Horde") then
        character.faction = faction[1]:lower()
    else miss("character.faction") end
    local level = read("UnitLevel", "player")
    if level and NS.Integer(level[1], 1, 255) then character.level = level[1] else miss("character.level") end

    for _, slot in ipairs(NS.SLOTS) do
        local path = "character.equipment." .. slot[1]
        local ids = read("GetInventoryItemID", "player", slot[2])
        local links = read("GetInventoryItemLink", "player", slot[2])
        local textures = read("GetInventoryItemTexture", "player", slot[2])
        local entry
        if not ids or not links or not textures then
            entry = unavailable(path, "inventory_api_unavailable")
        elseif ids[1] == nil and links[1] == nil and textures[1] == nil then
            entry = { status = "empty" }
        else
            local item, reason = NS.ParseItem(links[1])
            if not links[1] then
                entry = unavailable(path, "item_data_pending", NS.Integer(ids[1], 1) and ids[1], true)
            elseif not item then
                entry = unavailable(path, reason)
            elseif not NS.Integer(ids[1], 1) or ids[1] ~= item.id then
                entry = unavailable(path, "inventory_item_mismatch", item.id, true)
            else entry = { status = "equipped", item = item } end
        end
        character.equipment[slot[1]] = entry
    end

    if client.product == "wow_retail" then
        -- Retail is a button/transport diagnostic only. Do not interpret its
        -- talents, professions or skills using the Forever Warrior collectors.
        for _, path in ipairs({ "talents", "professions", "weapon_skills", "warrior" }) do
            miss("character." .. path)
        end
    else NS.CollectWarrior(character, read, miss, unsupport) end

    local candidate = {}
    local candidateID, candidateLink = source.id, source.link
    if source.slot then
        local slot = character.equipment[source.slot]
        if slot and slot.item then candidateID, candidateLink = slot.item.id, slot.item.link end
    end
    if candidateID then
        local info = read("C_Item.GetItemInfo", candidateLink or candidateID)
        local item, reason = NS.ParseItem(candidateLink or (info and info[2]))
        if item and item.id == candidateID then candidate.item = item
        else
            miss("candidate.item")
            if not info or not info[2] then pending(candidateID)
            else unsupport(reason or "candidate_item_mismatch") end
        end
        local location = info and info[9]
        if NS.Text(location, 64) and location:match("^INVTYPE_[A-Z0-9_]+$") then
            candidate.equip_location = location
        else
            miss("candidate.equip_location")
            if info and location == "" then unsupport("candidate_not_equippable")
            else pending(candidateID) end
        end
    else
        miss("candidate.item")
        miss("candidate.equip_location")
    end

    local timestamp
    local clock = read("GetServerTime")
    if clock and NS.Integer(clock[1], 1, 9007199254740991) then
        local formatted = read("date", "!%Y-%m-%dT%H:%M:%SZ", clock[1])
        if formatted and type(formatted[1]) == "string"
            and formatted[1]:match("^%d%d%d%d%-%d%d%-%d%dT%d%d:%d%d:%d%dZ$") then timestamp = formatted[1] end
    end
    if not timestamp then miss("captured_at") end
    local request = {
        protocol_version = 1, request_id = identity.request_id, session_id = identity.session_id,
        addon_version = NS.VERSION, client = client, captured_at = timestamp,
        trigger = { type = "sim", roll_id = source.roll_id or 0 },
        snapshot = { complete = #missing == 0 and #unsupported == 0,
            missing_fields = missing, unsupported_features = unsupported },
        character = character, candidate = candidate,
    }
    return request, retry
end
