--!strict
-- util: time and list words (the discobox TUI's, as agentui's
-- bin/reqlib.awk has them), and dbx9p's ctl files.

local util = {}

util.D = "/mnt/discobox"

-- epoch(s): an RFC 3339 time as seconds since 1970 (nil if it isn't one).
function util.epoch(s: string?): number?
	if not s then return nil end
	local y, mo, d, h, mi, sec, rest = s:match("^(%d+)-(%d+)-(%d+)T(%d+):(%d+):(%d+)(.*)$")
	if not y then return nil end
	local Y, M, Dd = tonumber(y) :: number, tonumber(mo) :: number, tonumber(d) :: number
	-- days from civil
	if M <= 2 then Y -= 1 end
	local era = Y // 400
	local yoe = Y - era * 400
	local mp = (M + 9) % 12
	local doy = (153 * mp + 2) // 5 + Dd - 1
	local doe = yoe * 365 + yoe // 4 - yoe // 100 + doy
	local t = (era * 146097 + doe - 719468) * 86400 + (tonumber(h) :: number) * 3600 + (tonumber(mi) :: number) * 60 + (tonumber(sec) :: number)
	local r = (rest :: string):gsub("^%.%d+", "")
	local sign, oh, om = r:match("^([+-])(%d%d):(%d%d)$")
	if sign then
		local off = (tonumber(oh) :: number) * 3600 + (tonumber(om) :: number) * 60
		t += if sign == "+" then -off else off
	end
	return t
end

function util.ago(s: string?): string
	local t = util.epoch(s)
	if not t then return "" end
	local n = now() - t
	if n < 60 then return "just now" end
	if n < 3600 then return math.floor(n / 60) .. "m ago" end
	if n < 86400 then return math.floor(n / 3600) .. "h ago" end
	return math.floor(n / 86400) .. "d ago"
end

function util.within(s: string?): string
	local t = util.epoch(s)
	if not t then return "" end
	local n = t - now()
	if n < 60 then return "in a moment" end
	if n < 3600 then return "in " .. math.floor(n / 60) .. "m" end
	if n < 86400 then return "in " .. math.floor(n / 3600) .. "h" end
	return "in " .. math.floor(n / 86400) .. "d"
end

-- dur(n): seconds as a lifetime: 7200 is "2 hours", 0 "forever".
function util.dur(v: string | number): string
	local n = tonumber(v) or 0
	if n == 0 then return "forever" end
	for _, u in { { 2592000, "month" }, { 604800, "week" }, { 86400, "day" }, { 3600, "hour" }, { 60, "minute" } } do
		local s, w = u[1] :: number, u[2] :: string
		if n % s == 0 then
			local k = n // s
			return k .. " " .. w .. (if k == 1 then "" else "s")
		end
	end
	return n .. "s"
end

-- list(s): a field holding a list, as JSON (["a","b"]) or words: "a, b".
function util.list(s: string?): string
	local t = (s or ""):match("^%s*(.-)%s*$") or ""
	if t:sub(1, 1) == "[" then
		local ok, v = pcall(json.decode, t)
		if ok and type(v) == "table" then
			local out: { string } = {}
			for _, x in v :: { any } do table.insert(out, tostring(x)) end
			return table.concat(out, ", ")
		end
	end
	local out: { string } = {}
	for w in t:gmatch("%S+") do table.insert(out, w) end
	return table.concat(out, ", ")
end

-- defproj(srv): the server's default project's directory (in a task).
function util.defproj(srv: string): string?
	local base = util.D .. "/servers/" .. srv .. "/projects"
	for _, p in fs.dirs(base) do
		if fs.field(base .. "/" .. p .. "/default") == "true" then return base .. "/" .. p end
	end
	return nil
end

-- ctl(path, line, secret): a command to a dbx9p ctl file, waited for (in a
-- task). Returns nil if it took it, else why not.
function util.ctl(path: string, line: string, secret: Secret?): string?
	local r = await(command(path, line, { secret = secret }))
	if r.state == "ok" then return nil end
	return r.error or "refused"
end

-- poke(path, verb): a command whose answer doesn't matter (refresh).
function util.poke(path: string, verb: string)
	command(path, verb)
end

return util
