--!strict
-- data: discobox, from dbx9p (mounted at /mnt/discobox: see mounts), as
-- queries: each is a loader whose result the runtime keeps in
-- session/cache/KEY, and loads again when follow() invalidates it from
-- dbx9p's events. Slots read these; they never read dbx9p themselves.
-- agentui's watch and the bin/ scripts that read dbx9p.

local T = require("lib/types")
local util = require("lib/util")
type Sel = T.Sel
type Row = T.Row
type Server = T.Server
type SelInfo = T.SelInfo
type Port = T.Port
type Request = T.Request
type Route = T.Route

local D = util.D
local data = {}

local selected = state.key("persist/selected", nil :: Sel?)
data.selected = selected

-- ---- Servers and their sandboxes ----

local function loadServers(): { Server }
	local out: { Server } = {}
	for _, s in fs.dirs(D .. "/servers") do
		table.insert(out, { name = s, primary = fs.field(D .. "/servers/" .. s .. "/primary") == "true", project = util.defproj(s) })
	end
	return out
end
function data.servers(): { Server }
	return query("servers", loadServers) or {}
end

local function loadRows(srv: string, project: string?): { Row }
	local rows: { Row } = {}
	if not project then return rows end
	-- id name title displayState programState parentSandboxId createdAt
	for _, l in (fs.read(project .. "/index") or ""):split("\n") do
		if l ~= "" then
			local f = l:split("\t")
			table.insert(rows, {
				server = srv, id = f[1] or "", name = f[2] or "", title = f[3] or "", display = f[4] or "",
				program = f[5] or "", parent = f[6] or "", created = f[7] or "",
			})
		end
	end
	return rows
end
-- rows(): every server's default project's sandboxes.
function data.rows(): { Row }
	local out: { Row } = {}
	for _, s in data.servers() do
		local p = s.project
		for _, r in query("rows/" .. s.name, function() return loadRows(s.name, p) end) or {} do table.insert(out, r) end
	end
	return out
end
function data.row(sel: Sel?): Row?
	if not sel then return nil end
	for _, r in data.rows() do
		if r.server == sel.server and r.id == sel.id then return r end
	end
	return nil
end
-- title(srv, id): a sandbox's title from the index: its title, else name.
function data.title(srv: string, id: string?): string
	if not id or id == "" then return "" end
	for _, r in data.rows() do
		if r.server == srv and r.id == id then return if r.title ~= "" then r.title else r.name end
	end
	return id
end

-- ---- The picked sandbox ----

local function loadSel(sel: Sel): SelInfo
	local gone: SelInfo = { gone = true, dir = "", display = "", tags = {}, term = nil, ports = {} }
	local dir: string? = nil
	for _, p in fs.dirs(D .. "/servers/" .. sel.server .. "/projects") do
		local d = D .. "/servers/" .. sel.server .. "/projects/" .. p .. "/sandboxes/" .. sel.id
		if fs.isdir(d) then dir = d end
	end
	if not dir then return gone end
	local d = dir :: string
	local tags: { [string]: string } = {}
	for _, l in (fs.read(d .. "/live/tags") or ""):split("\n") do
		local k, v = l:match("^([^=]+)=(.*)$")
		if k and v then tags[k] = v end
	end
	local term: { path: string, status: string }? = nil
	for _, e in fs.dirs(d .. "/execs") do
		if fs.field(d .. "/execs/" .. e .. "/primary") == "true" then
			term = { path = d .. "/execs/" .. e, status = fs.field(d .. "/execs/" .. e .. "/status") }
		end
	end
	local ports: { Port } = {}
	for _, k in fs.dirs(d .. "/ports") do
		local f = function(n: string): string return fs.field(d .. "/ports/" .. k .. "/" .. n) end
		table.insert(ports, { key = k, port = f("port"), loc = f("local"), protocol = f("protocol"), serviceId = f("serviceId"), serviceName = f("serviceName"), url = f("url") })
	end
	return { gone = false, dir = d, display = fs.field(d .. "/live/displayState"), tags = tags, term = term, ports = ports }
end
function data.sel(): SelInfo?
	local s = selected.get()
	if not s then return nil end
	local sel = s :: Sel
	return query("sel/" .. sel.server .. "/" .. sel.id, function() return loadSel(sel) end)
end

-- ---- Requests: every default project's inbox ----

local FIELDS = { "id", "sandboxId", "requesterSandboxId", "createdAt", "name", "envName", "justification", "secretId", "secretName", "cause", "host", "childName", "childSandboxId", "requesterName", "readOnly", "ttlSeconds", "grantTTLSeconds" }

local function loadRequest(srv: string, project: string, key: string): Request
	local e = project .. "/approval-requests/" .. key
	local kind = fs.field(e .. "/kind")
	local o = e .. "/" .. kind
	local v: { [string]: string } = {}
	local have: { [string]: boolean } = {}
	for _, x in fs.ls(o) do have[x.name] = true end
	for _, f in FIELDS do if have[f] then v[f] = fs.field(o .. "/" .. f) end end
	local j = fs.read(e .. "/json") or ""
	local parts: { string } = {}
	if j:find('"use":{', 1, true) then table.insert(parts, "use") end
	if j:find('"delegate":{', 1, true) then table.insert(parts, "delegate") end
	local routes: { [string]: { Route } } = {}
	for _, part in { "use", "delegate" } do
		local rs: { Route } = {}
		local ns = fs.dirs(o .. "/" .. part .. "/routes")
		table.sort(ns, function(a: string, b: string): boolean return (tonumber(a) or 0) < (tonumber(b) or 0) end)
		for _, n in ns do
			local r = o .. "/" .. part .. "/routes/" .. n
			table.insert(rs, { hosts = fs.field(r .. "/hosts"), paths = fs.field(r .. "/paths"), methods = fs.field(r .. "/methods") })
		end
		routes[part] = rs
	end
	return { server = srv, dir = project, key = key, kind = kind, v = v, parts = parts, routes = routes, add = fs.field(o .. "/use/add") }
end

local function loadRequests(): { Request }
	local jobs: { () -> any } = {}
	for _, s in data.serversNow() do
		local p = s.project
		if p then
			for _, key in fs.dirs(p .. "/approval-requests") do
				local srv, proj = s.name, p
				table.insert(jobs, function(): any return loadRequest(srv, proj, key) end)
			end
		end
	end
	local out: { Request } = {}
	for _, r in fs.many(jobs) do if r then table.insert(out, r :: Request) end end
	table.sort(out, function(a: Request, b: Request): boolean
		return (util.epoch(a.v.createdAt) or 0) > (util.epoch(b.v.createdAt) or 0)
	end)
	return out
end
-- serversNow(): the servers, read now (for a loader, which can't wait for
-- another query).
function data.serversNow(): { Server }
	return loadServers()
end
function data.requests(): { Request }
	return query("requests", loadRequests) or {}
end

-- where(r, part): a part's routes, each "METHODS HOSTS PATHS", by "; ".
function data.where(r: Request, part: string): string
	local out: { string } = {}
	for _, rt in r.routes[part] or {} do
		local w = util.list(rt.hosts)
		if rt.paths ~= "" then w ..= " " .. util.list(rt.paths) end
		if rt.methods ~= "" then w = util.list(rt.methods) .. " " .. w end
		table.insert(out, w)
	end
	return table.concat(out, "; ")
end

-- ---- Following dbx9p's events ----

local function pathOf(sel: Sel?): string?
	if not sel then return nil end
	return "^servers/" .. sel.server .. "/projects/[^/]+/sandboxes/" .. sel.id .. "(/?.*)$"
end

-- follow(line): one dbx9p event, `NAME PATH attr=value …`: what it
-- touches is loaded again.
function data.follow(line: string)
	local words = line:split(" ")
	local name, p = words[1], words[2]
	if name == "resync" or name == "lost" then return invalidate("") end
	if not p then return end
	local has: { [string]: boolean } = {}
	for i = 3, #words do
		local k = words[i]:match("^([^=]+)=")
		if k then has[k] = true end
	end
	local srv = p:match("^servers/([^/]+)") or ""
	local SB = "^servers/[^/]+/projects/[^/]+/sandboxes/[^/]+"
	local selp = pathOf(selected.get())
	local isSel = selp ~= nil and p:match(selp :: string) ~= nil
	local function reSel() if isSel then invalidate("sel/") end end
	if p:match(SB .. "/execs/[^/]+/") then return end
	if p:match(SB .. "/execs/[^/]+$") then
		if name == "new" or has.status then reSel() end
	elseif p:match(SB .. "/meta$") then
		if name == "update" and has.name then invalidate("rows/" .. srv); reSel() end
	elseif p:match(SB .. "/live$") or p:match(SB .. "/live/program$") then
		if name == "new" or has.displayState or has.state or has.parentSandboxId then invalidate("rows/" .. srv); reSel() end
		if has.tags then reSel() end
	elseif p:match(SB .. "/ports$") or p:match(SB .. "/ports/[^/]+$") then
		if name == "new" or name == "delete" or has["local"] or has.url or has.serviceName or has.protocol then reSel() end
	elseif p:match(SB .. "/") then
		return
	elseif p:match(SB .. "$") then
		if name == "new" or name == "delete" then invalidate("rows/" .. srv); reSel() end
	elseif p:match("^servers/[^/]+/projects/[^/]+/approval%-requests/[^/]+$") then
		if name == "new" or name == "delete" or has.kind then invalidate("requests") end
	elseif p:match("^servers/[^/]+/projects/[^/]+/secrets/[^/]+$") or p:match("^servers/[^/]+/projects/[^/]+/secret%-bindings/[^/]+$") then
		invalidate("secrets/" .. srv)
		invalidate("bindings/" .. srv)
	elseif p:match("^servers/[^/]+$") or p:match("^servers/[^/]+/projects/[^/]+$") then
		if name == "new" or name == "delete" then invalidate("") end
	end
end

return data
