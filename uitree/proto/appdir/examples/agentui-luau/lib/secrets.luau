--!strict
-- secrets: the secrets dialog (slot secrets: a server's default project's
-- secrets; never a value, the API has none to give), a new secret (slot
-- newsecret), a secret's bindings (slot bindings), and deleting a secret
-- or unbinding, asked first (slot confirm). agentui's bin/secrets(.awk),
-- bin/bindings(.awk), bin/opensecrets and
-- handlers/over/{secrets,newsecret,bindings,confirm}.

local T = require("lib/types")
local keys = require("lib/keys")
local data = require("lib/data")
local util = require("lib/util")
type SecretRow = T.SecretRow
type BindingRow = T.BindingRow

local secrets = {}

local function cell(s: string): string return (s:gsub("\t", " ")) end

-- The server the dialog shows: the last picked, else the primary, else
-- the first.
local function server(): string?
	local srvs = data.servers()
	local want = keys.secretsServer.get()
	for _, s in srvs do if s.name == want then return want end end
	for _, s in srvs do if s.primary then return s.name end end
	return if #srvs > 0 then srvs[1].name else nil
end
local function project(srv: string): string?
	for _, s in data.servers() do if s.name == srv then return s.project end end
	return nil
end

local function loadSecrets(srv: string, p: string): { SecretRow }
	local hc: { [string]: string } = {}
	for _, h in fs.dirs(p .. "/harness-configs") do hc[h] = fs.field(p .. "/harness-configs/" .. h .. "/name") end
	type B = { secretId: string, kind: string, target: string }
	local binds: { B } = {}
	for _, b in fs.dirs(p .. "/secret-bindings") do
		local function f(x: string): string return fs.field(p .. "/secret-bindings/" .. b .. "/" .. x) end
		table.insert(binds, { secretId = f("secretId"), kind = f("targetKind"), target = f("targetId") })
	end
	local asked: { [string]: boolean } = {}
	for _, r in fs.dirs(p .. "/approval-requests") do
		if r:sub(1, 8) == "refresh-" then asked[fs.field(p .. "/approval-requests/" .. r .. "/refresh/secretId")] = true end
	end
	local rows: { SecretRow } = {}
	for _, id in fs.dirs(p .. "/secrets") do
		local function v(x: string): string return fs.field(p .. "/secrets/" .. id .. "/" .. x) end
		local to: { string } = {}
		local rts = fs.dirs(p .. "/secrets/" .. id .. "/routes")
		table.sort(rts, function(a: string, b: string): boolean return (tonumber(a) or 0) < (tonumber(b) or 0) end)
		for _, r in rts do
			local h = util.list(fs.field(p .. "/secrets/" .. id .. "/routes/" .. r .. "/hosts")) .. (if fs.field(p .. "/secrets/" .. id .. "/routes/" .. r .. "/blocked") == "true" then " (blocked)" else "")
			if h ~= "" and not table.find(to, h) then table.insert(to, h) end
		end
		local mine = 0
		local who: { string } = {}
		for _, b in binds do
			if b.secretId == id then
				mine += 1
				local w = if b.kind == "sandbox" then data.title(srv, b.target) elseif b.kind == "project" then "every discobox" elseif b.kind == "harnessConfig" then "harness " .. (hc[b.target] or b.target) else b.target
				if not table.find(who, w) then table.insert(who, w) end
			end
		end
		local shown: { string } = { who[1], who[2] }
		local bind = if mine == 0 then "—" else (if mine == 1 then "1 binding" else mine .. " bindings") .. " · " .. table.concat(shown, ", ") .. (if #who > 2 then " and " .. (#who - 2) .. " more" else "")
		local st = v("staleAt")
		local stale = util.epoch(st)
		local val = if v("type") == "oauth" then "renews itself" elseif stale and stale <= now() then "stale " .. util.ago(st) elseif stale then "stale " .. util.within(st) else "never goes stale"
		if asked[id] then val ..= " · refresh asked" end
		local upd = if v("valueUpdatedAt") ~= "" then v("valueUpdatedAt") else v("updatedAt")
		if upd ~= "" then val ..= " · set " .. util.ago(upd) end
		local lim = if (tonumber(v("maxBindingTTLSeconds")) or 0) == 0 then "no limit" else "at most " .. util.dur(v("maxBindingTTLSeconds"))
		table.insert(rows, {
			id = id, name = v("name"), typ = v("type"), format = if v("format") ~= "" then v("format") else "from the value",
			to = if #to > 0 then table.concat(to, "; ") else "sent nowhere", bind = bind, val = val, lim = lim,
			made = if v("createdAt") ~= "" then util.ago(v("createdAt")) else "",
		})
	end
	table.sort(rows, function(a: SecretRow, b: SecretRow): boolean return a.name:lower() < b.name:lower() end)
	return rows
end

local function loadBindings(srv: string, p: string, sec: string): { BindingRow }
	local hc: { [string]: string } = {}
	for _, h in fs.dirs(p .. "/harness-configs") do hc[h] = fs.field(p .. "/harness-configs/" .. h .. "/name") end
	local rows: { BindingRow } = {}
	for _, b in fs.dirs(p .. "/secret-bindings") do
		local function v(x: string): string return fs.field(p .. "/secret-bindings/" .. b .. "/" .. x) end
		if v("secretId") == sec then
			local use, give = v("use") == "true", v("delegate") == "true"
			local how = if v("raw") ~= "" and v("raw") ~= "none" then "the value itself" elseif use and give then "uses, and given on" elseif give then "given on" else "a sentinel"
			if v("parentId") ~= "" then how ..= " · handed on" end
			local k, t = v("targetKind"), v("targetId")
			local who = if k == "sandbox" then "discobox " .. data.title(srv, t) elseif k == "project" then "every discobox in the project" elseif k == "harnessConfig" then "harness " .. (hc[t] or t) else k .. " " .. t
			local e = v("expiresAt")
			local at = util.epoch(e)
			table.insert(rows, { id = b, var = if v("envVar") ~= "" then v("envVar") else "—", how = how, who = who, lapse = if e == "" then "never" elseif at and at <= now() then "lapsed " .. util.ago(e) else util.within(e) })
		end
	end
	return rows
end

-- fill(n): the secrets dialog (slot secrets). Its rows load only while
-- it's open.
function secrets.fill(n: UiNode): UiNode
	local out = ui.with(n)
	local srvs: { string } = {}
	for _, s in data.servers() do table.insert(srvs, s.name .. "\t" .. s.name) end
	local srv = server()
	ui.set(out, "top/srv", { items = table.concat(srvs, "\n"), value = srv or "", controlled = { "value" } })
	if not srv or not ui.isOpen("secrets") then return out end
	local p = project(srv :: string)
	if not p then
		ui.set(out, "top/n", { text = "No default project on " .. srv })
		return out
	end
	local s, proj = srv :: string, p :: string
	local rows = query("secrets/" .. s, function(): { SecretRow } return loadSecrets(s, proj) end)
	if not rows then
		ui.set(out, "top/n", { text = "Loading…" })
		return out
	end
	local rs = rows :: { SecretRow }
	ui.set(out, "top/n", { text = if #rs == 0 then "No secrets in this project yet: New secret stores one." elseif #rs == 1 then "1 secret" else #rs .. " secrets" })
	local ls: { string } = {}
	for _, r in rs do
		table.insert(ls, table.concat({ r.id, cell(r.name), r.typ, cell(r.format), cell(r.to), cell(r.bind), r.val, r.lim, r.made }, "\t"))
	end
	ui.set(out, "list", { rows = table.concat(ls, "\n") })
	return out
end

function secrets.open()
	invalidate("secrets/")
	ui.reset("over/secrets")
	ui.open("secrets")
end
function secrets.reload() invalidate("secrets/") end

function secrets.fillBindings(n: UiNode): UiNode
	local b = keys.bindings.get()
	if not b then return n end
	local x = b :: { server: string, secret: string }
	local p = project(x.server)
	if not p then return n end
	local proj = p :: string
	local name = query("secretname/" .. proj .. "/" .. x.secret, function(): string return fs.field(proj .. "/secrets/" .. x.secret .. "/name") end) or x.secret
	local rows = query("bindings/" .. x.server .. "/" .. x.secret, function(): { BindingRow } return loadBindings(x.server, proj, x.secret) end) or {}
	local out = ui.with(n, { title = "Bindings of " .. name })
	ui.set(out, "sum", { text = if #rows == 0 then "Nothing is bound to it." elseif #rows == 1 then "1 binding stands on it." else #rows .. " bindings stand on it." })
	local ls: { string } = {}
	for _, r in rows do table.insert(ls, table.concat({ r.id, cell(r.var), r.how, cell(r.who), r.lapse }, "\t")) end
	ui.set(out, "list", { rows = table.concat(ls, "\n") })
	return out
end

function secrets.fillConfirm(n: UiNode): UiNode
	local c = keys.confirm.get()
	if not c then return n end
	local out = ui.with(n, { title = c.title })
	ui.set(out, "d", { text = c.text })
	ui.set(out, "actions/ok", { label = c.ok })
	return out
end

function secrets.fillNew(n: UiNode): UiNode
	return ui.with(n, { title = "New secret on " .. (keys.newsecret.get() or "") })
end

-- The picked secret, or a notification asking for one.
local function picked(): { server: string, project: string, id: string, name: string }?
	local srv = server()
	local id = ui.value("over/secrets/list"):match("^(%S+)")
	local p = if srv then project(srv :: string) else nil
	if not srv or not id or not p or not fs.isdir((p :: string) .. "/secrets/" .. (id :: string)) then
		ui.notify("info", "Pick a secret in the list first")
		return nil
	end
	return { server = srv :: string, project = p :: string, id = id :: string, name = fs.field((p :: string) .. "/secrets/" .. (id :: string) .. "/name") }
end

function secrets.setup(rotate: (x: { mode: string, server: string, project: string, secret: string, request: string?, cause: string? }) -> ())
	ui.on("change", "over/secrets/top/srv", function(ev: UiEvent)
		if ev.value and ev.value ~= "" then
			keys.secretsServer.set(ev.value :: string)
			ui.ctl("set over/secrets/list value=''")
		end
	end)
	ui.on("click", "#sec:*", function(ev: UiEvent)
		if ev.key == "sec:done" then return ui.close("secrets") end
		if ev.key == "sec:new" then
			local srv = server()
			if not srv or not project(srv :: string) then return ui.notify("info", (srv or "The server") .. " has no default project") end
			keys.newsecret.set(srv)
			-- A fresh form: the view's defaults.
			ui.reset("over/newsecret")
			return ui.open("newsecret")
		end
		local s = picked()
		if not s then return end
		local x = s :: { server: string, project: string, id: string, name: string }
		if ev.key == "sec:rotate" then
			rotate({ mode = "replace", server = x.server, project = x.project, secret = x.id, request = nil, cause = nil })
		elseif ev.key == "sec:bindings" then
			keys.bindings.set({ server = x.server, secret = x.id })
			invalidate("bindings/")
			ui.reset("over/bindings")
			ui.open("bindings")
		elseif ev.key == "sec:delete" then
			local n = 0
			for _, b in fs.dirs(x.project .. "/secret-bindings") do
				if fs.field(x.project .. "/secret-bindings/" .. b .. "/secretId") == x.id then n += 1 end
			end
			keys.confirm.set({ what = "delete-secret", server = x.server, id = x.id, title = "Delete secret", ok = "Delete",
				text = "Delete “" .. x.name .. "” from " .. x.server .. "? Its live bindings (" .. n .. ") are all taken back, and a discobox holding a sentinel for it keeps a placeholder that now resolves to nothing." })
			ui.open("confirm")
		end
	end)
	ui.on("click", "#bnd:*", function(ev: UiEvent)
		local b = keys.bindings.get()
		if ev.key == "bnd:done" or not b then return ui.close("bindings") end
		local x = b :: { server: string, secret: string }
		local id = ui.value("over/bindings/list"):match("^(%S+)")
		local rows = query("bindings/" .. x.server .. "/" .. x.secret, function(): { BindingRow } return {} end) or {}
		local row: BindingRow? = nil
		for _, r in rows do if r.id == id then row = r end end
		if not row then return ui.notify("info", "Pick a binding in the list first") end
		local r = row :: BindingRow
		keys.confirm.set({ what = "unbind", server = x.server, id = r.id, title = "Unbind", ok = "Unbind",
			text = "Take back " .. r.var .. " for " .. r.who .. "? The credential stops resolving at once, wherever it is being used. The request that produced it stays approved, because it is history." })
		ui.open("confirm")
	end)
	ui.on("close", "over/confirm", function() keys.confirm.clear() end)
	ui.on("click", "#cf:*", function(ev: UiEvent)
		local c = keys.confirm.get()
		keys.confirm.clear()
		ui.close("confirm")
		if not c or ev.key ~= "cf:ok" then return end
		local x = c :: { what: string, server: string, id: string, title: string, ok: string, text: string }
		local p = project(x.server)
		if not p then return end
		local proj = p :: string
		if x.what == "delete-secret" then
			local err = util.ctl(proj .. "/secrets/" .. x.id .. "/ctl", "delete")
			if err then return ui.notify("error", "Could not delete it: " .. err) end
			ui.notify("success", "Deleted the secret")
			util.poke(proj .. "/secrets/ctl", "refresh")
			util.poke(proj .. "/secret-bindings/ctl", "refresh")
			invalidate("secrets/")
			ui.ctl("set over/secrets/list value=''")
		elseif x.what == "unbind" then
			local err = util.ctl(proj .. "/secret-bindings/" .. x.id .. "/ctl", "delete")
			if err then return ui.notify("error", "Could not unbind: " .. err) end
			ui.notify("success", "Unbound")
			util.poke(proj .. "/secret-bindings/ctl", "refresh")
			invalidate("bindings/")
			invalidate("secrets/")
		end
	end)
	-- A new secret: the form is read when Create is pressed; the value is a
	-- Secret, sent in the command and nowhere else.
	local F = "over/newsecret/f"
	local function clearValue() ui.ctl("set " .. F .. "/value/in value=''") end
	ui.on("close", "over/newsecret", clearValue)
	ui.on("click", "#new:*", function(ev: UiEvent)
		if ev.key == "new:cancel" then clearValue(); return ui.close("newsecret") end
		local srv = keys.newsecret.get() or ""
		local p = project(srv)
		local secret = ui.secret(F .. "/value/in")
		clearValue()
		local function val(f: string): string return ui.value(F .. "/" .. f .. "/in") end
		local name = val("name")
		local to: { string } = {}
		for h in val("to"):gmatch("%S+") do table.insert(to, '"' .. h:gsub('["\\]', "") .. '"') end
		if name == "" or #to == 0 or ui.isEmpty(secret) then return ui.notify("warning", "A secret needs a name, where it may be sent, and its value") end
		if not p then return ui.notify("error", srv .. " has no default project") end
		local args = { "name=" .. ui.quote(name), "type=token", 'routes=[{"hosts":[' .. table.concat(to, ",") .. "]}]", "maxBindingTTLSeconds=" .. val("limit") }
		if val("lasts") ~= "0" then table.insert(args, "ttlSeconds=" .. val("lasts")) end
		if val("format") ~= "" then table.insert(args, "format=" .. ui.quote(val("format"))) end
		if val("raw") == "on" then table.insert(args, "allowRaw=true") end
		local err = util.ctl((p :: string) .. "/secrets/ctl", "new " .. table.concat(args, " ") .. " 'value.token={secret}'", secret)
		if err then return ui.notify("error", "Could not create " .. name .. ": " .. err) end
		ui.close("newsecret")
		ui.notify("success", "Created " .. name .. " on " .. srv)
		util.poke((p :: string) .. "/secrets/ctl", "refresh")
		invalidate("secrets/")
	end)
end

return secrets
