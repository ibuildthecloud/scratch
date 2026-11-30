-- init: the appdir Luau runtime. Run by luauhost in h9, in the app
-- directory. See ../DESIGN.md: three filesystems (fs1 the window at
-- $ui, fs2 client state at /mnt/state, fs3 backends such as
-- /mnt/discobox), one loop, handlers that write fs2 and send commands,
-- and the window as a projection: templates (view/*.ui) whose slots are
-- filled by the app's components.
--
-- The app is app.luau, and the modules it requires from its directory.
-- It runs in an environment of its own: the API below and Luau's safe
-- libraries. It can't reach `host`.

local ROOTDIR = (host.args[1] :: string):match("^(.*)/[^/]*$") or "."

-- ---- Runtime modules (require is luauhost's: ROOTDIR/NAME.luau) ----

local json = require("json")
local doc = require("doc")
local model = require("model")

-- ---- Paths ----

local UI = host.getenv("ui") or "/9/mnt/ui"
local NS = UI:match("^(/9)/") or "" -- where Plan 9's namespace is, in our view
local WIN = UI .. "/win/main"
local STATE = NS .. "/mnt/state"
local LOG = ".appdir.log"
host.write(LOG, "")

local function log(...)
	local parts = {}
	for i = 1, select("#", ...) do parts[i] = tostring((select(i, ...))) end
	local s = table.concat(parts, " ")
	host.append(LOG, s .. "\n")
	host.log("luau: " .. s)
end

-- ---- Tasks: coroutines the loop resumes ----

type Tx = { writes: { [string]: any }, old: { [string]: any }, after: { () -> () } }
type Task = { co: thread, what: string, tx: Tx?, handler: boolean }

local DELETE = table.freeze({})
local tasks = {} :: { [string]: Task } -- waiting on an async id
local queue = {} :: { { what: string, fn: () -> (), handler: boolean, key: string?, ev: any } }
local current: Task? = nil -- the handler running (one at a time)
local running: Task? = nil -- the task being resumed now
local nextId = 0
local function newId(): string
	nextId += 1
	return tostring(nextId)
end

-- await(id): in a task, wait for host event id; returns it.
local function awaitHost(id: string): any
	assert(running, "fs3 access, commands and await only work in handlers, loaders and streams")
	tasks[id] = running :: Task
	return coroutine.yield()
end

-- ---- fs2: client state ----

local cache = {} :: { [string]: any }
local ver = {} :: { [string]: number }
local changed = false
local tracking: { [string]: number }? = nil

local function bump(path: string)
	changed = true
	local p = path
	while true do
		ver[p] = (ver[p] or 0) + 1
		local i = p:find("/[^/]*$")
		if not i then break end
		p = p:sub(1, i - 1)
	end
	ver[""] = (ver[""] or 0) + 1
end

local function track(path: string)
	if tracking then (tracking :: any)[path] = ver[path] or 0 end
end

local function freeze(v: any): any
	if type(v) == "table" and not table.isfrozen(v) then
		for _, x in v do freeze(x) end
		table.freeze(v)
	end
	return v
end
local function copy(v: any): any
	if type(v) ~= "table" then return v end
	local mt = getmetatable(v)
	if type(mt) == "table" and (mt :: any).__secret then error("a secret can't be stored") end
	local c = {}
	for k, x in v do c[k] = copy(x) end
	if mt == json.object then setmetatable(c, json.object) end
	return c
end
local function same(a: any, b: any): boolean
	if a == b then return true end
	if type(a) ~= "table" or type(b) ~= "table" then return false end
	return json.encode(a) == json.encode(b)
end

local function persistWrite(path: string, v: any)
	local parts = path:split("/")
	local dir = STATE
	for i = 1, #parts - 1 do
		dir ..= "/" .. parts[i]
		host.mkdir(dir)
	end
	if v == DELETE then
		host.remove(STATE .. "/" .. path)
	else
		local ok, err = host.write(STATE .. "/" .. path, json.encode(v, true) .. "\n")
		if not ok then log("state " .. path .. ": " .. tostring(err)) end
	end
end

local txNow: Tx? = nil -- the transaction of the handler running

local state = {}
function state.get(path: string): any
	track(path)
	return cache[path]
end
function state.set(path: string, v: any)
	assert(type(path) == "string" and (path:match("^persist/") or path:match("^session/")), "state paths start persist/ or session/")
	local c = if v == nil then nil else freeze(copy(v))
	if same(cache[path], c) then return end
	if txNow then
		local tx = txNow :: Tx
		if tx.old[path] == nil then tx.old[path] = if cache[path] == nil then DELETE else cache[path] end
		tx.writes[path] = if c == nil then DELETE else c
	else
		persistWrite(path, if c == nil then DELETE else c)
	end
	cache[path] = c
	bump(path)
end
function state.delete(path: string) state.set(path, nil) end
-- list(path): the names under path.
function state.list(path: string): { string }
	track(path)
	local out, pre = {}, path .. "/"
	for k in cache do
		if k:sub(1, #pre) == pre then
			local n = k:sub(#pre + 1):match("^[^/]+")
			if n and not table.find(out, n) then table.insert(out, n) end
		end
	end
	table.sort(out)
	return out
end

local function loadStateDir(rel: string)
	for _, e in host.ls(STATE .. "/" .. rel) or {} do
		local p = rel .. "/" .. e.name
		if e.dir then
			loadStateDir(p)
		else
			local s = host.read(STATE .. "/" .. p)
			if s then
				local ok, v = pcall(json.decode, s)
				cache[p] = freeze(if ok then v else s:gsub("\n$", ""))
			end
		end
	end
end

-- An fs2 event: a change from anyone (ours come back too, equal).
local onDevEval: (string) -> ()
local function stateEvent(line: string)
	local m1: string?, m2: string? = line:match("^(%S+) (%S+)")
	if m1 == nil or m2 == nil or m2 == "-" then return end
	local name: string, path: string = m1 :: string, m2 :: string
	if name == "update" then
		local s = host.read(STATE .. "/" .. path)
		if not s then return end
		local ok, v = pcall(json.decode, s)
		v = freeze(if ok then v else (s:gsub("\n$", "")))
		if path == "session/dev/eval" and type(v) == "string" then return onDevEval(v) end
		if not same(cache[path], v) then cache[path] = v; bump(path) end
	elseif name == "delete" then
		local pre = path .. "/"
		for k in table.clone(cache) do
			if k == path or k:sub(1, #pre) == pre then cache[k] = nil; bump(k) end
		end
	end
end

-- ---- fs1: the window ----

type TypeInfo = { defaults: { [string]: string }, flags: { [string]: boolean }, mirror: { [string]: boolean } }
local typeCache: { [string]: TypeInfo } = {}
-- What the user changes (the renderer mirrors it), for types whose spec
-- doesn't say: by prop name.
local MIRROR: { [string]: boolean } = { value = true, expanded = true, collapsed = true, open = true, query = true, sort = true, widths = true, selection = true, page = true, origin = true, layout = true }
local function types(t: string): TypeInfo
	local c = typeCache[t]
	if c then return c end
	local d: TypeInfo = { defaults = {}, flags = {}, mirror = {} }
	local any = false
	for _, l in ((host.read(UI .. "/types/" .. t .. "/spec") or ""):split("\n")) do
		local w: { string } = {}
		for x in l:gmatch("%S+") do table.insert(w, x) end
		if w[1] == "prop" and w[2] then
			local def: string? = nil
			for _, x in w do
				if x:sub(1, 8) == "default=" then def = x:sub(9) end
				if x == "mirror" then d.mirror[w[2]] = true; any = true end
			end
			d.defaults[w[2]] = def or (w[3] == "bool" and "off" or "")
		elseif w[1] == "word" and table.find(w, "kind=flag") then
			for i = 2, #w do if not w[i]:find("=") then d.flags[w[i]] = true end end
		end
	end
	if not any then
		for k in d.defaults do
			if MIRROR[k] or (k == "size" and t == "panel") then d.mirror[k] = true end
		end
	end
	typeCache[t] = d
	return d
end

local function read1(p: string): string?
	local s = host.read(p)
	if s and s:sub(-1) == "\n" then s = s:sub(1, -2) end
	return s
end

local function live(): model.Model
	local t = read1(WIN .. "/tree") or "div root"
	local o = read1(WIN .. "/over/tree")
	local ok, roots = pcall(doc.parse, t .. "\n")
	local over = {}
	if o and o ~= "" then
		local ok2, os = pcall(doc.parse, o .. "\n")
		if ok2 then over = os end
	end
	return { root = if ok then roots[1] else model.h("div", "root"), over = over }
end

-- ctl(lines): lines to the window's ctl in one write, a refused batch then
-- a line at a time (so the rest applies, and the bad one is named).
-- Returns the lines refused.
local stats = { events = 0, lines = 0, tasks = 0, renders = 0, writes = 0, refused = 0 }
local function writeCtl(lines: { string }): { string }
	local refused = {}
	if #lines == 0 then return refused end
	stats.writes += 1
	if host.write(WIN .. "/ctl", table.concat(lines, "\n") .. "\n", "u") then return refused end
	for _, l in lines do
		local ok, err = host.write(WIN .. "/ctl", l .. "\n", "u")
		if not ok then
			stats.refused += 1
			table.insert(refused, l)
			log("refused (" .. tostring(err) .. "): " .. (l:split("\n"))[1])
		end
	end
	return refused
end

-- ---- The app's registrations ----

type Reg = {
	handlers: { any },
	slots: { [string]: (any) -> any },
	streams: { [string]: (string) -> () },
	loads: { () -> () },
	keeps: { any },
	timers: { [string]: { ms: number, fn: () -> () } },
}
local function freshReg(): Reg
	return { handlers = {}, slots = {}, streams = {}, loads = {}, keeps = {}, timers = {} }
end
local reg: Reg = freshReg()

-- ---- The view: templates and slots ----

local tmpl: model.Model = { root = model.h("div", "root"), over = {} }
local tmplGen = 0
local have: model.Model? = nil
local want: model.Model? = nil
local resets = {} :: { [string]: boolean }
local refusedOps = {} :: { [string]: boolean }
local gen = {} :: { [string]: number } -- a node's life: bumped when it's made

type ResourceDecl = { key: string, params: any, node: string?, start: (any) -> (() -> ())? }
type Reaction = { fn: (any) -> any, deps: { [string]: number }?, result: any, base: any, tmplGen: number, resources: { ResourceDecl } }
local reactions = {} :: { [string]: Reaction }
local declaring: { any }? = nil -- resources declared by the slot running

local function stale(r: Reaction): boolean
	if not r.deps then return true end
	for p, v in r.deps :: any do
		if (ver[p] or 0) ~= v then return true end
	end
	return false
end

local function fill(name: string, base: doc.Node): doc.Node?
	local fn = reg.slots[name]
	if not fn then return nil end
	local r = reactions[name]
	if not r or r.fn ~= fn or r.tmplGen ~= tmplGen or stale(r) then
		r = r or { fn = fn, tmplGen = tmplGen, resources = {} } :: any
		local rr = r :: Reaction
		rr.fn = fn
		rr.tmplGen = tmplGen
		local prevT, prevD = tracking, declaring
		tracking, declaring = {}, {}
		local ok, res = pcall(fn, base)
		rr.deps = tracking :: any
		local decl = declaring :: any
		tracking, declaring = prevT, prevD
		if ok then
			rr.result = res
			rr.resources = decl
		else
			log("slot " .. name .. ": " .. tostring(res))
			if rr.result == nil then rr.result = base end
		end
		reactions[name] = rr
	end
	local res = (reactions[name] :: Reaction).result
	if type(res) == "table" and res.type then return res end
	return base
end

-- The app's files as last settled (see filesChanged).
local settledText = {} :: { [string]: string }

local function loadTemplates(): boolean
	local m = settledText["view/main.ui"] or host.read("view/main.ui")
	local o = settledText["view/overlays.ui"] or host.read("view/overlays.ui") or ""
	local ok, err = pcall(function()
		local roots = doc.parse(assert(m, "no view/main.ui"))
		assert(#roots == 1, "view/main.ui: want one root")
		local over = if o ~= "" then doc.parse(o) else {}
		model.markSlots(roots[1])
		for _, x in over do model.markSlots(x) end
		tmpl = { root = roots[1], over = over }
	end)
	if not ok then log("view: " .. tostring(err) .. " (kept the last one)"); return false end
	tmplGen += 1
	changed = true
	return true
end

-- ---- Overlays: session/open/NAME ----

local openNow = {} :: { [string]: boolean } -- what the window has open

-- ---- Resources: things that live while their identity does ----

type Res = { key: string, id: string, stop: (() -> ())? }
local resources = {} :: { [string]: Res }

-- ---- Rendering ----

local after = {} :: { () -> () } -- direct fs1 writes, after the render

local function commit(tx: Tx)
	for p, v in tx.writes do persistWrite(p, v) end
	for _, f in tx.after do table.insert(after, f) end
end
local function rollback(tx: Tx)
	for p, v in tx.old do
		cache[p] = if v == DELETE then nil else v
		bump(p)
	end
end

local function resume(t: Task, ...: any)
	local prevRun, prevTx = running, txNow
	running, txNow = t, t.tx
	local ok, err = coroutine.resume(t.co, ...)
	running, txNow = prevRun, prevTx
	if not ok then
		log(t.what .. ": " .. tostring(err))
		if t.tx then rollback(t.tx :: Tx) end
		if current == t then current = nil end
	elseif coroutine.status(t.co) == "dead" then
		if t.tx then commit(t.tx :: Tx) end
		if current == t then current = nil end
		changed = true
	end
end

-- startTask(what, fn, tx): a coroutine, run now (until it waits).
local function startTask(what: string, fn: () -> (), tx: Tx?)
	stats.tasks += 1
	local t: Task = { co = coroutine.create(fn), what = what, tx = tx, handler = false }
	resume(t)
end


local function compute()
	want = model.compose(tmpl, fill)
end

local function render()
	compute()
	stats.renders += 1
	if not have then return end
	local base = have :: model.Model
	local pre = {}
	local ix = model.index(base)
	for p in resets do
		if ix[p] then base = model.without(base, p); table.insert(pre, "delete " .. p) end
	end
	resets = {}
	local ops = model.diff(base, want :: model.Model, types)
	local send = table.clone(pre)
	for _, o in ops do
		if o:sub(1, 1) == "#" then log(o:sub(3))
		elseif not refusedOps[o] then table.insert(send, o) end
	end
	local refused = writeCtl(send)
	have = model.clone(want :: model.Model)
	if #refused > 0 then
		for _, o in refused do refusedOps[o] = true end
		have = live()
	end
	for _, o in send do
		local p = o:match("^new %S+ (%S+)")
		if p and not table.find(refused, o) then gen[p] = (gen[p] or 0) + 1 end
	end
	-- Overlays: open what state says is open, close the rest.
	for _, o in (want :: model.Model).over do
		local wantOpen = cache["session/open/" .. o.name] == true
		if (openNow[o.name] or false) ~= wantOpen then
			host.write(WIN .. "/over/" .. o.name .. "/ctl", (wantOpen and "open" or "close") .. "\n", "u")
			openNow[o.name] = wantOpen
		end
	end
	-- Resources: what the slots declare, kept while the same.
	local wantRes: { [string]: ResourceDecl } = {}
	for _, r in reactions do
		for _, d in r.resources do wantRes[d.key] = d end
	end
	for key, r in resources do
		local d = wantRes[key]
		local id = d and json.encode({ d.params or {}, d.node and gen[d.node] or 0 })
		if not d or id ~= r.id then
			resources[key] = nil
			if r.stop then
				local ok, err = pcall(r.stop)
				if not ok then log("resource " .. key .. " stop: " .. tostring(err)) end
			end
		end
	end
	for key, d in wantRes do
		if not resources[key] then
			local r: Res = { key = key, id = json.encode({ d.params or {}, d.node and gen[d.node] or 0 }) }
			resources[key] = r
			startTask("resource " .. key, function()
				local stop = d.start(d.params)
				if resources[key] == r then r.stop = stop elseif type(stop) == "function" then stop() end
			end, nil)
		end
	end
	-- Direct writes, now that the window shows what they follow.
	local a = after
	after = {}
	for _, f in a do
		local ok, err = pcall(f)
		if not ok then log("ui: " .. tostring(err)) end
	end
end

-- patch(ev): the user changed a node: what it has now, into `have`.
local PATCH = { change = true, select = true, expand = true, collapse = true, resize = true, toggle = true }
local function patch(ev: doc.Event)
	if not have or (ev.win and ev.win ~= "main") or ev.path == "-" then return end
	local n = model.index(have :: model.Model)[ev.path]
	if not n then return end
	for k in types(n.type).mirror do
		local v = read1(WIN .. "/" .. (ev.path == "." and "" or ev.path .. "/") .. k)
		if v ~= nil then
			if v == "" then doc.del(n.props, k) else doc.set(n.props, k, v) end
		end
	end
	changed = true
end

-- ---- The loop ----

local STATE_EVENTS = { change = true, select = true, resize = true, move = true, scroll = true, hover = true }
local function enqueue(what: string, fn: () -> (), key: string?, ev: any)
	if ev and STATE_EVENTS[ev.name] then
		for i, q in queue do
			if q.ev and q.ev.name == ev.name and q.ev.path == ev.path and q.ev.win == ev.win then table.remove(queue, i); break end
		end
	end
	if key then
		for _, q in queue do if q.key == key then return end end
	end
	table.insert(queue, { what = what, fn = fn, handler = true, key = key, ev = ev })
end

local function runNext()
	if current or #queue == 0 then return end
	local q = table.remove(queue, 1) :: any
	stats.tasks += 1
	local t: Task = { co = coroutine.create(q.fn), what = q.what, tx = { writes = {}, old = {}, after = {} }, handler = true }
	current = t
	resume(t)
end

-- ---- Matching handlers ----

local function glob(p: string): string
	local out: { string } = {}
	local i = 1
	while i <= #p do
		local c = p:sub(i, i)
		if c == "*" and p:sub(i + 1, i + 1) == "*" then table.insert(out, ".*"); i += 2
		elseif c == "*" then table.insert(out, "[^/]*"); i += 1
		elseif c:match("[%^%$%(%)%%%.%[%]%+%-%?]") then table.insert(out, "%" .. c); i += 1
		else table.insert(out, c); i += 1 end
	end
	return "^" .. table.concat(out) .. "$"
end

local function dispatch(ev: doc.Event)
	local hs = {}
	for _, h in reg.handlers do
		local nameOk = h.names == nil or h.names[ev.name]
		local winOk = if ev.win == nil then h.win == "main" else ev.win == h.win
		local subject = if h.byKey then ev.key else ev.path
		if nameOk and winOk and subject:match(h.pat) then table.insert(hs, h) end
	end
	if #hs == 0 then return end
	enqueue(ev.line, function()
		for _, h in hs do h.fn(ev) end
	end, nil, ev)
end

-- A user's close (Esc, ×, outside) is a request the host holds until it's
-- answered: answered here, and the overlay's state follows.
local function seen(ev: doc.Event)
	if ev.win == "main" then
		local o = ev.path:match("^over/([^/]+)$")
		if o and (ev.name == "open" or ev.name == "close") then
			local seq = ev.attrs.seq
			if ev.name == "close" and seq then host.write(WIN .. "/" .. ev.path .. "/ctl", "close seq=" .. seq .. "\n", "u") end
			openNow[o] = ev.name == "open"
			local p = "session/open/" .. o
			if (cache[p] == true) ~= (ev.name == "open") then
				cache[p] = ev.name == "open"
				persistWrite(p, cache[p])
				bump(p)
			end
		end
	end
	if PATCH[ev.name] then patch(ev) end
end

-- ---- Streams: a reader per file, reopened when it ends ----

local streams = {} :: { [string]: { path: string, backoff: number } }
local function openStream(id: string)
	local s = streams[id]
	host.stream(id, s.path)
end

-- ---- Queries: fs3 data, cached in session/cache/KEY ----

type Query = { loader: () -> any, loading: boolean, stale: boolean, err: string? }
local queries = {} :: { [string]: Query }

-- cachePath(key): where a query's result is in fs2: one file per key, a
-- key's / and % escaped, so keys (dir:/a/b and dir:/a/b/c) can't collide.
local function cachePath(key: string): string
	return "session/cache/" .. ((key:gsub("%%", "%%25")):gsub("/", "%%2F"))
end

local function loadQuery(key: string)
	local q = queries[key]
	if not q or q.loading then return end
	q.loading, q.stale = true, false
	startTask("query " .. key, function()
		local ok, v = pcall(q.loader)
		q.loading = false
		if ok then
			q.err = nil
			local p = cachePath(key)
			local c = freeze(copy(v))
			if not same(cache[p], c) then
				cache[p] = c
				persistWrite(p, if c == nil then DELETE else c)
				bump(p)
			end
		else
			local e = tostring(v)
			q.err = e
			log("query " .. key .. ": " .. e)
		end
		if q.stale then loadQuery(key) end
	end, nil)
end

-- ---- The API apps see ----

local Secret = { __secret = true, __tostring = function() return "<secret>" end }
local secrets = setmetatable({}, { __mode = "k" }) :: { [any]: string }

local function sendLater(f: () -> ())
	if txNow then table.insert((txNow :: Tx).after, f) else table.insert(after, f); changed = true end
end

local ui = {}
ui.h = model.h
ui.with = model.with
ui.set = model.set
ui.find = model.find
ui.NONE = model.NONE
ui.quote = doc.quote
function ui.slots(t: { [string]: (any) -> any })
	for k, f in t do reg.slots[k] = f end
end
function ui.on(names: string, where: string, fn: (any) -> (), opts: { win: string? }?)
	local set = nil
	if names ~= "*" then
		set = {}
		for n in names:gmatch("[^|]+") do set[n] = true end
	end
	local byKey = where:sub(1, 1) == "#"
	table.insert(reg.handlers, { names = set, byKey = byKey, pat = glob(byKey and where:sub(2) or where), fn = fn, win = opts and opts.win or "main" })
end
function ui.open(name: string) state.set("session/open/" .. name, true) end
function ui.close(name: string) state.set("session/open/" .. name, false) end
function ui.isOpen(name: string): boolean return state.get("session/open/" .. name) == true end
function ui.reset(path: string) resets[path] = true; changed = true end
-- value(path): a node's value now (widget state, for a handler).
function ui.value(path: string): string
	return ((read1(WIN .. "/" .. path .. "/value") or ""):split("\n"))[1]
end
-- file(rel): a file of $ui (rel from $ui), read now.
function ui.file(rel: string): string? return read1(UI .. "/" .. rel) end
function ui.ctl(lines: string | { string })
	local l = if type(lines) == "string" then { lines } else lines
	sendLater(function() writeCtl(l :: { string }) end)
end
function ui.verb(path: string, v: string)
	sendLater(function()
		local ok, err = host.write(WIN .. "/" .. path .. "/ctl", v .. "\n", "u")
		if not ok then log(path .. ": " .. v .. ": " .. tostring(err)) end
	end)
end
-- write(rel, data): a $ui file (rel from $ui: theme/mode, win/debug/tree).
function ui.write(rel: string, data: string)
	sendLater(function()
		local ok, err = host.write(UI .. "/" .. rel, data, rel:match("/ctl$") and "u" or "w")
		if not ok then log(rel .. ": " .. tostring(err)) end
	end)
end
function ui.notify(kind: string, text: string)
	ui.ctl("notify " .. doc.quote(text) .. " type=" .. kind)
end
-- secret(path): an input's value as a Secret: it can go into a command
-- ({secret} in the line), and nowhere else.
function ui.secret(path: string): any
	local s = setmetatable({}, Secret)
	secrets[s] = ui.value(path)
	return s
end
function ui.isEmpty(s: any): boolean return (secrets[s] or "") == "" end
-- keep(path, prop, statePath): a widget prop kept in state, checked every
-- second; give it back as the node's initial value.
function ui.keep(path: string, prop: string, statePath: string)
	table.insert(reg.keeps, { path = path, prop = prop, state = statePath })
end
-- resource{ key, params, node, start }: declared while rendering. Lives
-- while params (and node's life) stay the same; start(params) returns
-- how to stop it.
function ui.resource(d: { key: string, params: any, node: string?, start: (any) -> (() -> ())? })
	assert(declaring, "ui.resource is for slots")
	table.insert(declaring :: any, d)
end
-- pipe(rw, out, keys): copy rw to out and keys to rw (a terminal),
-- in a child; returns how to stop it.
function ui.pipe(rw: string, out: string, keys: string): () -> ()
	local id = newId()
	local pid = host.pipe(id, NS .. rw, WIN .. "/" .. out, WIN .. "/" .. keys)
	return function() if pid then host.kill(pid) end end
end

-- fs3 (and other mounts): read in tasks, never in slots. Paths are Plan
-- 9's (/mnt/discobox/…).
local fs = {}
local function noSlot() assert(not declaring and not tracking, "fs3 is read in loaders and handlers, not while rendering") end
function fs.read(p: string): string?
	noSlot()
	local id = newId()
	host.async(id, "read", NS .. p)
	local e = awaitHost(id)
	if not e.ok then return nil end
	return e.value
end
-- field(p): a field file, its lines joined by spaces ("" if none).
function fs.field(p: string): string
	local s = fs.read(p) or ""
	local out = {}
	for _, l in s:split("\n") do if l ~= "" then table.insert(out, l) end end
	return table.concat(out, " ")
end
function fs.ls(p: string): { { name: string, dir: boolean } }
	noSlot()
	local id = newId()
	host.async(id, "ls", NS .. p)
	local e = awaitHost(id)
	if not e.ok or type(e.value) ~= "table" then return {} end
	local list: { { name: string, dir: boolean } } = e.value
	table.sort(list, function(a: { name: string, dir: boolean }, b: { name: string, dir: boolean }): boolean return a.name < b.name end)
	return list
end
function fs.dirs(p: string): { string }
	local out = {}
	for _, e in fs.ls(p) do if e.dir then table.insert(out, e.name) end end
	return out
end
function fs.isdir(p: string): boolean
	local s = host.stat(NS .. p)
	return s ~= nil and s.dir
end
-- many(fns): run each function in its own task, and wait for all.
function fs.many(fns: { () -> any }): { any }
	local out, left = {}, #fns
	if left == 0 then return out end
	local id = newId()
	local me = running
	for i, f in fns do
		startTask("many", function()
			local ok, v = pcall(f)
			out[i] = if ok then v else nil
			left -= 1
			if left == 0 then
				local t = tasks[id]
				if t then tasks[id] = nil; resume(t) end
			end
		end, nil)
	end
	if left > 0 then awaitHost(id) end
	return out
end
-- write(p, data): a whole file on a mount (a copy into a sandbox's files,
-- or into Downloads). In tasks.
function fs.write(p: string, data: string): (boolean, string?)
	noSlot()
	local ok, err = host.write(NS .. p, data, "w")
	return ok == true, err
end
function fs.mkdir(p: string): boolean return host.mkdir(NS .. p) ~= nil end
function fs.stat(p: string) return host.stat(NS .. p) end

-- command(ctl, line, opts): a command to a backend's ctl, beside the loop.
-- Its result goes to session/commands/ID ({ state, what, answer|error });
-- await(id) waits for it. opts.secret replaces {secret} in the line
-- (quotes doubled), and is never stored or shown.
local function command(ctl: string, line: string, opts: { what: string?, secret: any }?): string
	local id = newId()
	local what = opts and opts.what or line:match("^%S+")
	local p = "session/commands/" .. id
	local sec: string? = nil
	if opts and opts.secret then sec = secrets[opts.secret] end
	local real = line
	if sec then
		local quoted = (sec:gsub("'", "''"))
		real = (line:gsub("{secret}", function() return quoted end))
	end
	cache[p] = freeze({ state = "pending", what = what })
	bump(p)
	host.async(id, "ctl", NS .. ctl, real)
	tasks[id] = {
		what = "command " .. id, handler = false,
		co = coroutine.create(function(e: any)
			local r = { state = e.ok and "ok" or "error", what = what }
			local text: string = e.value or e.err or ""
			-- A command that carried a secret keeps no answer (a backend may
			-- echo what it was sent), and its error is shown only without
			-- the secret, as sent or as quoted.
			if sec ~= nil and sec ~= "" then
				local s = sec :: string
				for _, form in { s, (s:gsub("'", "''")) } do
					if form ~= "" and text:find(form, 1, true) then text = "(the answer quoted the secret, so it isn't shown)" end
				end
				if e.ok then text = "" end
			end
			if e.ok then
				if text ~= "" then r.answer = text end
			else
				r.error = text
			end
			cache[p] = freeze(r)
			persistWrite(p, r)
			bump(p)
		end),
	} :: any
	return id
end
local function await(id: string): any
	local p = "session/commands/" .. id
	while true do
		local r = cache[p]
		if r and r.state ~= "pending" then return r end
		local w = newId()
		host.timer(w, 20)
		awaitHost(w)
	end
end

-- query(key, loader): what loader() returns, from session/cache/KEY;
-- loaded on first use (nil until then), and again after invalidate.
local function query(key: string, loader: () -> any): any
	local q = queries[key]
	if not q then
		local nq: Query = { loader = loader, loading = false, stale = true, err = nil }
		q = nq
		queries[key] = nq
	end
	q.loader = loader
	local v = state.get(cachePath(key))
	if q.stale and not q.loading then
		local k = key
		sendLater(function() loadQuery(k) end)
	end
	return v
end
-- invalidate(prefix): the queries whose key starts with prefix load again.
local function invalidate(prefix: string)
	for k, q in queries do
		if k:sub(1, #prefix) == prefix then
			if q.loading then q.stale = true else q.stale = true; loadQuery(k) end
		end
	end
end
-- reload(prefix): the queries whose key starts with prefix, loaded again
-- now, in this task, which waits for them.
local function reload(prefix: string)
	for k, q in queries do
		if k:sub(1, #prefix) == prefix then
			local ok, v = pcall(q.loader)
			if ok then
				q.err, q.stale = nil, false
				local p = cachePath(k)
				local c = freeze(copy(v))
				if not same(cache[p], c) then
					cache[p] = c
					persistWrite(p, if c == nil then DELETE else c)
					bump(p)
				end
			else
				q.err = tostring(v)
			end
		end
	end
end

local function queryError(key: string): string?
	track(cachePath(key))
	return queries[key] and queries[key].err
end

-- What apps get of state: typed keys (app.d.luau), and listing.
local appState = {
	key = function(path: string, default: any)
		return {
			get = function(): any
				local v = state.get(path)
				if v == nil then return default end
				return v
			end,
			set = function(v: any) state.set(path, v) end,
			clear = function() state.set(path, nil) end,
			path = path,
		}
	end,
	list = state.list,
}

local api = {
	state = appState, ui = ui, fs = fs,
	command = command, await = await, query = query, invalidate = invalidate, reload = reload, queryError = queryError,
	stream = function(path: string, fn: (string) -> ()) reg.streams[path] = fn end,
	onLoad = function(fn: () -> ()) table.insert(reg.loads, fn) end,
	every = function(ms: number, key: string, fn: () -> ()) reg.timers[key] = { ms = ms, fn = fn } end,
	soon = function(key: string, fn: () -> ()) enqueue("soon " .. key, fn, key, nil) end,
	-- sleep(ms): in a task, wait.
	sleep = function(ms: number)
		local w = newId()
		host.timer(w, ms)
		awaitHost(w)
	end,
	log = log,
	now = host.now,
	json = { encode = json.encode, decode = json.decode },
	stats = stats,
}

-- ---- Loading the app ----

local SAFE = {
	assert = assert, error = error, ipairs = ipairs, next = next, pairs = pairs, pcall = pcall, xpcall = xpcall,
	select = select, tonumber = tonumber, tostring = tostring, type = type, typeof = typeof, unpack = unpack,
	rawget = rawget, rawset = rawset, rawequal = rawequal, rawlen = rawlen, setmetatable = setmetatable, getmetatable = getmetatable,
	string = string, table = table, math = math, utf8 = utf8, bit32 = bit32, buffer = buffer,
	os = { time = os.time, clock = os.clock, date = os.date }, print = log,
}

local loads = 0
local function loadApp(first: boolean)
	loads += 1
	local cacheMods: { [string]: any } = {}
	local env: { [any]: any }
	local function appRequire(name: string): any
		local file = ((name:gsub("^%./", "")):gsub("%.luau$", "")) .. ".luau"
		if cacheMods[file] then return cacheMods[file] end
		local src = host.read(file)
		if not src then error("require: no " .. file) end
		local f, err = host.load(src, file, env)
		if not f then error(err) end
		cacheMods[file] = f()
		return cacheMods[file]
	end
	env = setmetatable({ require = appRequire }, { __index = function(_, k) return api[k] or SAFE[k] end })
	-- Types are enforced: the app is checked (strict, against app.d.luau)
	-- before it runs, and isn't run if it doesn't check.
	local problems = host.check(".", { "app.luau" }, host.read(ROOTDIR .. "/app.d.luau") or "")
	if #problems > 0 then
		log("app.luau doesn't type-check" .. (first and ", so it isn't run:" or " (kept the last one):"))
		for _, p in problems do log("  " .. p) end
		return
	end
	local old = reg
	reg = freshReg()
	local ok, err = pcall(function()
		local main: any = appRequire("app")
		if type(main) == "function" then (main :: () -> ())() end
	end)
	if not ok then
		log("app.luau failed" .. (first and "" or " (kept the last one)") .. ": " .. tostring(err))
		if not first then reg = old; return end
	end
	-- Streams: a reader per file, for good; a reload changes who reads.
	for path in reg.streams do
		if not streams["s:" .. path] then
			streams["s:" .. path] = { path = path, backoff = 1 }
			openStream("s:" .. path)
		end
	end
	-- Slots run again with the new code.
	for k in reactions do reactions[k] = nil end
	-- Timers.
	for key, t in reg.timers do host.timer("every:" .. key, t.ms) end
	for _, f in reg.loads do enqueue("onLoad", f, nil, nil) end
	changed = true
	if not first then log("app reloaded") end
end

-- ---- Watching the app's files ----

-- The app's code and templates are watched by content, not by time (h9
-- gives a file's time in seconds, so two saves in one second can look
-- the same), and a change counts only once two reads in a row agree (an
-- editor's save can be read half-written).
local applied = {} :: { [string]: string } -- what's loaded now
local lastRead = {} :: { [string]: string } -- what the last check read
local function scan(dir: string, out: { string })
	for _, e in host.ls(dir) or {} do
		local p = (dir == "." and "" or dir .. "/") .. e.name
		if e.dir then
			if e.name:sub(1, 1) ~= "." and e.name ~= "state" and e.name ~= "ui" then scan(p, out) end
		elseif p:match("%.luau$") or p:match("^view/") then
			table.insert(out, p)
		end
	end
end
local function filesChanged(): (boolean, boolean)
	local paths: { string } = {}
	scan(".", paths)
	local now: { [string]: string } = {}
	local pending = false
	for _, p in paths do
		local text = host.read(p)
		if text then
			if lastRead[p] ~= text then pending = true end
			lastRead[p] = text
			now[p] = text
		end
	end
	for p in table.clone(lastRead) do if not now[p] then lastRead[p] = nil end end
	-- Something is still being written: look again next time.
	if pending then return false, false end
	local code, view = false, false
	local function mark(p: string) if p:match("^view/") then view = true else code = true end end
	for p, text in now do if applied[p] ~= text then mark(p) end end
	for p in applied do if not now[p] then mark(p) end end
	applied = now
	settledText = now
	return code, view
end

-- ui/: files written to $ui at start (theme, assets).
local function loadUiDir(rel: string)
	for _, e in host.ls("ui" .. rel) or {} do
		local p = rel .. "/" .. e.name
		if e.dir then loadUiDir(p)
		else
			local s = host.read("ui" .. p)
			if s then host.write(UI .. p, s) end
		end
	end
end

-- ---- Dev: session/dev/eval ----

onDevEval = function(src: string)
	enqueue("dev eval", function()
		local env = setmetatable({}, { __index = function(_, k: string): any
			if k == "reactions" then return reactions end
			if k == "want" then return want end
			if k == "model" then return function() return doc.serialize((want :: any).root) end end
			return api[k] or SAFE[k]
		end })
		local f, err = host.load("return " .. src, "eval", env)
		if not f then f, err = host.load(src, "eval", env) end
		local out
		if not f then out = "error: " .. tostring(err)
		else
			local ok, r = pcall(f :: any)
			if ok then
				local okj, s = pcall(json.encode, r, true)
				out = if type(r) == "string" then r elseif okj then s else tostring(r)
			else
				out = "error: " .. tostring(r)
			end
		end
		-- Plain text, for dev to print; not state anyone reads.
		host.mkdir(STATE .. "/session/dev")
		host.write(STATE .. "/session/dev/out", out .. "\n")
	end, nil, nil)
end

-- ---- Start ----

local function start()
	log("starting")
	host.stream("trace", UI .. "/trace")
	host.stream("events", UI .. "/events")
	if host.stat(STATE) then
		loadStateDir("persist")
		loadStateDir("session")
		host.stream("state", STATE .. "/events")
	else
		log("no client state at /mnt/state: state lives in memory only")
		STATE = "/tmp/appdir-state"
		host.mkdir(STATE)
	end
	for k in cache do if k:match("^session/open/") or k:match("^session/commands/") or k:match("^session/dev/") then cache[k] = nil end end
	local w = read1("view/window")
	if w then
		local l = {}
		for _, x in w:split("\n") do if not x:match("^%s*#") and x:match("%S") then table.insert(l, x) end end
		writeCtl(l)
	end
	loadUiDir("")
	-- Twice: a file settles once two reads agree.
	filesChanged()
	filesChanged()
	loadTemplates()
	loadApp(true)
	-- The first render is one document: the window's tree in one write.
	compute()
	host.write(WIN .. "/tree", doc.serialize((want :: model.Model).root))
	have = { root = live().root, over = {} }
	if #have.root.children == 0 and #(want :: model.Model).root.children > 0 then log("the view didn't load: see the uitree: lines") end
	changed = true
	host.timer("files", 500)
	host.timer("keep", 1000)
	log("ready")
end

start()

while true do
	runNext()
	-- Render when the queue is empty (a burst of events, one render), or
	-- sooner if a handler left direct writes (a drop's accept) waiting.
	if not current and changed and (#queue == 0 or #after > 0) then
		changed = false
		render()
	end
	local e = host.wait(if #queue > 0 and not current then 0 else -1)
	if e then
		local kind, id = e.kind, e.id
		if kind == "line" and id == "events" then
			stats.events += 1
			local ev = doc.parseEvent(e.line or "")
			if ev.name == "resync" then
				-- first line
			elseif ev.name == "lost" then
				log("events lost: reading the window again")
				if have then have = live() end
				changed = true
			elseif ev.name == "gone" and ev.path == "-" then
				log("app gone"); break
			elseif ev.name == "close" and ev.win == "main" and ev.path == "." then
				log("window closed"); break
			else
				seen(ev)
				if not (ev.attrs.via == "ctl" and (ev.name == "change" or ev.name == "select")) then dispatch(ev) end
			end
		elseif kind == "end" and id == "events" then
			log("events ended"); break
		elseif kind == "line" and id == "trace" then
			local l = e.line or ""
			if l:sub(1, 6) == "error " then log("uitree: " .. l) end
		elseif kind == "line" and id == "state" then
			stateEvent(e.line or "")
		elseif kind == "line" and streams[id] then
			stats.lines += 1
			local s = streams[id]
			s.backoff = 1
			local fn = reg.streams[s.path]
			local line: string = e.line or ""
			if fn then enqueue(s.path .. ": " .. line:sub(1, 60), function() fn(line) end, nil, nil) end
		elseif kind == "end" and streams[id] then
			local s = streams[id]
			log(s.path .. ": ended" .. (e.err ~= "" and " (" .. tostring(e.err) .. ")" or "") .. "; again in " .. s.backoff .. "s")
			host.timer("reopen:" .. id, s.backoff * 1000)
			s.backoff = math.min(s.backoff * 2, 30)
		elseif kind == "timer" and id:sub(1, 7) == "reopen:" then
			openStream(id:sub(8))
		elseif kind == "timer" and id == "files" then
			local code, view = filesChanged()
			if view and loadTemplates() then log("view reloaded") end
			if code then enqueue("reload", function() loadApp(false) end, "reload", nil) end
			host.timer("files", 500)
		elseif kind == "timer" and id == "keep" then
			for _, k in reg.keeps do
				local v = read1(WIN .. "/" .. k.path .. "/" .. k.prop)
				if v and v ~= "" and cache[k.state] ~= v then
					cache[k.state] = v
					persistWrite(k.state, v)
					bump(k.state)
					if have then
						local n = model.index(have :: model.Model)[k.path]
						if n then doc.set(n.props, k.prop, v) end
					end
				end
			end
			host.timer("keep", 1000)
		elseif kind == "timer" and id:sub(1, 6) == "every:" then
			local t = reg.timers[id:sub(7)]
			if t then
				enqueue("every " .. id:sub(7), t.fn, id, nil)
				host.timer(id, t.ms)
			end
		elseif tasks[id] then
			local t = tasks[id]
			tasks[id] = nil
			resume(t, e)
		end
	end
end
