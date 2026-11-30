local _, NS = ...

NS.VERSION = "0.1.0-dev"
NS.MAX_BYTES = 256 * 1024
NS.MAX_ATTEMPTS = 6
NS.RETRY_SECONDS = 0.5
NS.API_NAMES = {
    "GetBuildInfo", "UnitGUID", "UnitClass", "UnitRace", "UnitFactionGroup", "UnitLevel",
    "GetInventoryItemID", "GetInventoryItemLink", "GetInventoryItemTexture",
    "C_Item.GetItemInfo", "C_Item.RequestLoadItemDataByID", "C_Timer.After",
    "GetServerTime", "GetTimePreciseSec", "date", "issecretvalue", "InCombatLockdown", "CreateFrame",
    "C_ClassTalents.GetActiveConfigID", "C_Traits.GetConfigsByType", "C_Traits.GetConfigInfo",
    "C_Traits.ConfigHasStagedChanges", "C_Traits.GetTreeNodes", "C_Traits.GetNodeInfo",
    "C_Traits.GetEntryInfo", "C_Traits.GetDefinitionInfo", "GetProfessions", "GetProfessionInfo",
    "C_SkillInfo.GetSkillLineInfoByID", "C_SpellBook.IsSpellKnown", "UnitExists", "UnitCreatureFamily",
    "C_Container.GetContainerNumSlots", "C_Container.GetContainerItemID", "C_Container.GetContainerItemLink",
    "hooksecurefunc", "GetLootRollItemLink", "GroupLootFrame_SetupItemDisplay", "GroupLootFrame_OnShow",
}

function NS.Resolve(name)
    local value = _G
    for part in name:gmatch("[^.]+") do
        if type(value) ~= "table" then return nil end
        value = value[part]
    end
    if type(value) == "function" then return value end
end

local function pack(...)
    return { n = select("#", ...), ... }
end

-- Apply the same guard to API returns and event/post-hook arguments, before
-- using any of them as a table key, comparing them, or formatting diagnostics.
function NS.Public(...)
    local values = pack(...)
    local secret = NS.Resolve("issecretvalue")
    local visited, budget = {}, 4096
    local function public(value, depth)
        if secret then
            local ok, restricted = pcall(secret, value)
            if not ok or restricted then return false end
        end
        if type(value) == "table" then
            if visited[value] or depth > 8 then return false end
            visited[value] = true
            for key, child in pairs(value) do
                budget = budget - 1
                if budget < 0 or not public(key, depth + 1) or not public(child, depth + 1) then return false end
            end
            visited[value] = nil
        end
        return true
    end
    for index = 1, values.n do
        if not public(values[index], 0) then return false end
    end
    return true
end

-- Never compare, format, or serialize a secret API return. Errors and secrets
-- become missing data, including on client builds with different restrictions.
function NS.Call(name, ...)
    local fn = NS.Resolve(name)
    if not fn then return nil, "api_missing:" .. name end
    local result = pack(pcall(fn, ...))
    if not result[1] then return nil, "api_error:" .. name end
    local values = {}
    for index = 2, result.n do
        local value = result[index]
        if not NS.Public(value) then return nil, "restricted_value:" .. name end
        values[index - 1] = value
    end
    return values
end

function NS.Integer(value, minimum, maximum)
    return type(value) == "number" and value == value and value >= minimum
        and value <= (maximum or 2147483647) and value == math.floor(value)
end

function NS.Text(value, maximum)
    return type(value) == "string" and #value > 0 and #value <= maximum
end

function NS.Identifier(value)
    return NS.Text(value, 128) and value:match("^[A-Za-z0-9][A-Za-z0-9._:%-]*$") ~= nil
end

-- The suffix is field 7, after the enchant and four gem fields. Retain the
-- complete original link, including unique IDs, bonus IDs, and future fields.
-- Forever 1.60.1 (build 70790) colours links by quality name, as in
-- "|cnIQ2:|Hitem:6201::::::::10:1491:::::::::|h[Lithe Boots]|h|r". A crafted
-- item names its maker in field 18 ("...::::::::Player-0000-0000000A:|h"), so
-- fields may hold letters; the service decides which fields it accepts.
function NS.ParseItem(link)
    if not NS.Text(link, 2048) then return nil, "invalid_item_link" end
    local payload = link:match("^item:([%w:%-]+)$")
        or link:match("^|c%x%x%x%x%x%x%x%x|Hitem:([%w:%-]+)|h.-|h|r$")
        or link:match("^|cn[%w_]+:|Hitem:([%w:%-]+)|h.-|h|r$")
        or link:match("^|Hitem:([%w:%-]+)|h.-|h$")
    if not payload then return nil, "invalid_item_link" end
    local fields = {}
    for field in (payload .. ":"):gmatch("(.-):") do fields[#fields + 1] = field end
    local id = tonumber(fields[1])
    if not NS.Integer(id, 1) then return nil, "invalid_item_id" end
    local item = { id = id, link = link }
    for _, meta in ipairs({ { 2, "enchant_id", 0 }, { 7, "random_suffix_id", -2147483648 } }) do
        local raw = fields[meta[1]]
        if raw and raw ~= "" then
            local value = tonumber(raw)
            if not NS.Integer(value, meta[3]) then return nil, "invalid_" .. meta[2] end
            item[meta[2]] = value
        end
    end
    return item
end

function NS.Client()
    local info, reason = NS.Call("GetBuildInfo")
    local client = { product = "wow_forever" }
    if not info then return client, false, reason end
    if NS.Text(info[1], 64) then client.version = info[1] end
    if NS.Integer(tonumber(info[2]), 1) then client.build = tonumber(info[2]) end
    if NS.Integer(info[4], 1) then client.interface = info[4] end
    -- Mainline's project ID alone does not identify Forever. This is a family
    -- guard based on the measured baseline, not certification of any build.
    local supported = client.version and client.version:match("^1%.60%.") ~= nil
        and client.interface == 16001
    if supported then return client, true end
    -- Forever also reports MAINLINE. Check its own metadata first; Retail is
    -- permitted only as a UI test client and never becomes an engine target.
    if NS.Public(WOW_PROJECT_ID, WOW_PROJECT_MAINLINE) and NS.Integer(WOW_PROJECT_MAINLINE, 1)
        and WOW_PROJECT_ID == WOW_PROJECT_MAINLINE and client.interface and client.interface >= 100000 then
        client.product = "wow_retail"
        return client, false, "retail_ui_test_only"
    end
    return client, false, "unrecognized_forever_client"
end
