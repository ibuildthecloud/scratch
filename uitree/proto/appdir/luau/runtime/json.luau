--!strict
-- json: values as fs2 holds them. encode sorts object keys, so the same
-- value is always the same text (a write of an equal value is a no-op).
-- A secret (runtime's Secret) can't be encoded: it never reaches a file.

local json = {}

local escapes = { ['"'] = '\\"', ["\\"] = "\\\\", ["\b"] = "\\b", ["\f"] = "\\f", ["\n"] = "\\n", ["\r"] = "\\r", ["\t"] = "\\t" }

local function str(s: string): string
	return '"' .. s:gsub('[%c"\\]', function(c)
		return escapes[c] or string.format("\\u%04x", string.byte(c))
	end) .. '"'
end

local function isArray(t: any): boolean
	local n = 0
	for k in t do
		if type(k) ~= "number" then return false end
		n += 1
	end
	return n == #t
end

local function enc(v: any, pretty: boolean, ind: string): string
	local t = type(v)
	if v == nil then return "null" end
	if t == "boolean" then return v and "true" or "false" end
	if t == "number" then
		if v ~= v or v == math.huge or v == -math.huge then error("json: can't encode " .. tostring(v)) end
		if v == math.floor(v) and math.abs(v) < 1e15 then return string.format("%d", v) end
		return string.format("%.17g", v)
	end
	if t == "string" then return str(v) end
	if t == "table" then
		local mt: any = getmetatable(v :: any)
		if type(mt) == "table" and mt.__secret then error("a secret can't be stored") end
		local nl = pretty and "\n" .. ind .. "\t" or ""
		local close = pretty and "\n" .. ind or ""
		local sep = pretty and ": " or ":"
		if next(v) == nil then return isArray(v) and getmetatable(v) ~= json.object and "[]" or "{}" end
		local parts = {}
		if isArray(v) then
			for _, x in ipairs(v) do table.insert(parts, enc(x, pretty, ind .. "\t")) end
			return "[" .. nl .. table.concat(parts, "," .. nl) .. close .. "]"
		end
		local keys = {}
		for k in v do
			if type(k) ~= "string" then error("json: object keys must be strings") end
			table.insert(keys, k)
		end
		table.sort(keys)
		for _, k in keys do table.insert(parts, str(k) .. sep .. enc(v[k], pretty, ind .. "\t")) end
		return "{" .. nl .. table.concat(parts, "," .. nl) .. close .. "}"
	end
	error("json: can't encode a " .. t)
end

-- json.object: setmetatable({}, json.object) encodes as {} when empty.
json.object = {}

function json.encode(v: any, pretty: boolean?): string
	return enc(v, pretty == true, "")
end

local unescape: { [string]: string } = { b = "\b", f = "\f", n = "\n", r = "\r", t = "\t", ['"'] = '"', ["\\"] = "\\", ["/"] = "/" }

function json.decode(s: string): any
	local i = 1
	local function ws()
		i = (s:find("[^ \t\r\n]", i) :: number?) or #s + 1
	end
	local value: () -> any
	local function err(what: string): never
		error(string.format("json: %s at %d", what, i))
	end
	local function strv(): string
		i += 1
		local out: { string } = {}
		while true do
			local c = s:sub(i, i)
			if c == "" then err("unterminated string") end
			if c == '"' then i += 1; break end
			if c == "\\" then
				local e = s:sub(i + 1, i + 1)
				local m: string? = unescape[e]
				if m then
					table.insert(out, m)
					i += 2
				elseif e == "u" then
					local cp = tonumber(s:sub(i + 2, i + 5), 16) or err("bad \\u")
					i += 6
					if cp >= 0xD800 and cp <= 0xDBFF and s:sub(i, i + 1) == "\\u" then
						local lo = tonumber(s:sub(i + 2, i + 5), 16) or 0
						cp = 0x10000 + (cp - 0xD800) * 0x400 + (lo - 0xDC00)
						i += 6
					end
					table.insert(out, utf8.char(cp))
				else
					err("bad escape")
				end
			else
				local j = s:find('["\\]', i) or #s + 1
				table.insert(out, s:sub(i, j - 1))
				i = j
			end
		end
		return table.concat(out)
	end
	value = function(): any
		ws()
		local c = s:sub(i, i)
		if c == "{" then
			i += 1
			local t: { [string]: any } = {}
			setmetatable(t, json.object)
			ws()
			if s:sub(i, i) == "}" then i += 1; return t end
			while true do
				ws()
				if s:sub(i, i) ~= '"' then err("want a key") end
				local k = strv()
				ws()
				if s:sub(i, i) ~= ":" then err("want :") end
				i += 1
				t[k] = value()
				ws()
				local d = s:sub(i, i)
				i += 1
				if d == "}" then return t end
				if d ~= "," then err("want , or }") end
			end
		elseif c == "[" then
			i += 1
			local t = {}
			ws()
			if s:sub(i, i) == "]" then i += 1; return t end
			while true do
				table.insert(t, value())
				ws()
				local d = s:sub(i, i)
				i += 1
				if d == "]" then return t end
				if d ~= "," then err("want , or ]") end
			end
		elseif c == '"' then
			return strv()
		elseif s:sub(i, i + 3) == "true" then
			i += 4; return true
		elseif s:sub(i, i + 4) == "false" then
			i += 5; return false
		elseif s:sub(i, i + 3) == "null" then
			i += 4; return nil
		else
			local num: string? = s:match("^-?%d+%.?%d*[eE]?[-+]?%d*", i)
			if num == nil or num == "" then err("unexpected " .. (c == "" and "end" or c)) end
			local n = num :: string
			i += #n
			return tonumber(n)
		end
	end
	local v = value()
	ws()
	if i <= #s then err("trailing text") end
	return v
end

return json
