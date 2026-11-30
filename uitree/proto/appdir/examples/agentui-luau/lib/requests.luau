--!strict
-- requests: what waits on you. The requests sheet (slot requests: a card
-- per request), the answer dialog (slot answer) for a credential or
-- trust request, answering (approve, deny, dismiss), and the value dialog
-- (slot rotate) for a refresh's new value or a replaced one. agentui's
-- bin/requests(.awk), bin/answer(.awk), bin/approve, bin/decide,
-- bin/rotate and handlers/over/{requests,answer,rotate}. The words are
-- the discobox TUI's.

local T = require("lib/types")
local keys = require("lib/keys")
local data = require("lib/data")
local util = require("lib/util")
type Request = T.Request
type AnswerInfo = T.AnswerInfo
type SavedSecret = T.SavedSecret
type Cert = T.Cert

type Kind = { k: string, icon: string, act: string, res: string }
local KINDS: { [string]: Kind } = {
	credential = { k = "credential request", icon = "key-round", act = "answer", res = "secret-requests" },
	trust = { k = "trust request", icon = "shield-check", act = "answer", res = "trust-requests" },
	refresh = { k = "refresh request", icon = "refresh-cw", act = "refresh", res = "secret-refresh-requests" },
	adoption = { k = "adoption request", icon = "users-round", act = "approve", res = "adoption-requests" },
	apiAccess = { k = "API access request", icon = "plug", act = "approve", res = "api-access-requests" },
}

type Card = { kind: Kind, subj: string, line: string, wh: { string }, why: string }

local function card(r: Request): Card?
	local K = KINDS[r.kind]
	if not K then return nil end
	local function f(k: string): string return r.v[k] or "" end
	local sb = if f("sandboxId") ~= "" then f("sandboxId") else f("requesterSandboxId")
	local box = data.title(r.server, sb)
	local name = if f("name") ~= "" then f("name") elseif f("envName") ~= "" then f("envName") else "a credential"
	local c: Card = { kind = K, subj = "", line = "", wh = {}, why = "" }
	local function has(p: string): boolean return table.find(r.parts, p) ~= nil end
	local function because(prefix: string): string return if f("justification") ~= "" then prefix .. f("justification") else "" end
	if r.kind == "credential" then
		local what = if f("name") ~= "" and f("envName") ~= "" then f("name") .. " (" .. f("envName") .. ")" else name
		c.subj = if has("use") and has("delegate") then name .. " · to use and to delegate" elseif has("delegate") then name .. " · to delegate" else name
		c.line = "Discobox “" .. box .. "” asked for “" .. what .. "”."
		if has("use") and data.where(r, "use") ~= "" then table.insert(c.wh, "This box: " .. data.where(r, "use")) end
		if has("delegate") and data.where(r, "delegate") ~= "" then table.insert(c.wh, "Its workers: " .. data.where(r, "delegate")) end
		c.why = because("Purpose: ")
	elseif r.kind == "trust" then
		c.subj = "trust of " .. f("host")
		c.line = "Discobox “" .. box .. "” asked to trust " .. f("host") .. "."
		c.why = because("Reason (box's words): ")
	elseif r.kind == "refresh" then
		c.subj = if f("secretName") ~= "" then f("secretName") else f("secretId")
		c.line = "“" .. c.subj .. "” needs a new value: " .. (if f("cause") == "stale" then "its value is past the lifetime it was given." else "an upstream refused its value.")
		c.why = "Needed by " .. (if sb ~= "" then "“" .. box .. "”" else "the control plane") .. "."
	elseif r.kind == "adoption" then
		local child = if f("childName") ~= "" then f("childName") else data.title(r.server, f("childSandboxId"))
		c.subj = "adoption of " .. child
		c.line = "Let “" .. (if f("requesterName") ~= "" then f("requesterName") else box) .. "” lead “" .. child .. "”?" .. (if f("readOnly") == "true" then " The target has wider egress. The requesting box may only read it." else "")
		c.why = because("Reason (box's words): ")
	else
		c.subj = "discobox API access"
		c.line = "Discobox “" .. box .. "” asked for discobox API access."
		c.why = because("Reason (box's words): ")
	end
	return c
end

local function waiting(): { Request }
	local out: { Request } = {}
	for _, r in data.requests() do if KINDS[r.kind] then table.insert(out, r) end end
	return out
end

-- btn: a button with its bare words (variant, size).
local function btn(name: string, label: string, tag: string, words: { string }): UiNode
	return ui.h("button", name, { label = label, tag = tag, words = words })
end

local requests = {}

-- fill(n): the requests sheet (slot requests).
function requests.fill(n: UiNode): UiNode
	local rs = waiting()
	local out = ui.with(n)
	ui.set(out, "body/sum", { text = if #rs == 0 then "Nothing is waiting." elseif #rs == 1 then "1 waiting on you" else #rs .. " waiting on you" })
	local cards: { UiNode } = {}
	if #rs == 0 then
		table.insert(cards, ui.h("text", "none", { text = "Nothing is waiting. Requests from your discoboxes show here.", style = "text-sm text-color=muted-foreground py=24 text-center" }))
	end
	for _, r in rs do
		local c = card(r)
		if c then
			local t = r.server .. ":" .. r.key
			local kids: { UiNode } = {
				ui.h("div", "h", { style = "h-flex items-center gap=8" }, {
					ui.h("icon", "i", { name = c.kind.icon, style = "text-color=muted-foreground flex-shrink-0" }),
					ui.h("text", "k", { text = c.kind.k, style = "text-xs font-medium text-color=muted-foreground flex-1" }),
					ui.h("text", "at", { text = util.ago(r.v.createdAt) .. " · " .. r.server, style = "text-xs text-color=muted-foreground" }),
				}),
				ui.h("text", "s", { text = c.subj, style = "text-sm font-semibold" }),
				ui.h("text", "l", { text = c.line, style = "text-xs" }),
			}
			for j, w in c.wh do table.insert(kids, ui.h("text", "w" .. j, { text = w, style = "text-xs font-family=Hack text-color=muted-foreground" })) end
			if c.why ~= "" then table.insert(kids, ui.h("text", "y", { text = c.why, style = "text-xs text-color=muted-foreground" })) end
			local go = if c.kind.act == "answer" then btn("go", "Answer…", "req:answer:" .. t, { "primary", "sm" })
				elseif c.kind.act == "refresh" then btn("go", "Refresh…", "req:refresh:" .. t, { "primary", "sm" })
				else btn("go", "Approve", "req:approve:" .. t, { "primary", "sm" })
			local no = if c.kind.act == "refresh" then btn("no", "Dismiss", "req:dismiss:" .. t, { "outline", "sm" }) else btn("no", "Deny", "req:deny:" .. t, { "outline", "sm" })
			table.insert(kids, ui.h("div", "a", { style = "h-flex justify-end gap=6 pt=4" }, { no, go }))
			-- A card is named by its request: one going redraws no other.
			table.insert(cards, ui.h("div", r.server .. "-" .. r.key, { style = "v-flex gap=6 p=12 rounded-lg border-1 border-color=border" }, kids))
		end
	end
	ui.set(out, "body/list/cards", nil, cards)
	return out
end

local function find(srv: string, key: string): Request?
	for _, r in data.requests() do if r.server == srv and r.key == key then return r end end
	return nil
end

-- decide(verb, r, words): answer a request on its own resource; say how
-- it went, and read the inbox again. false if refused. In a task.
local function decide(verb: string, r: Request, words: { string }): boolean
	local K = KINDS[r.kind]
	if not K then ui.notify("error", "Unknown kind of request: " .. r.kind); return false end
	local id = r.v.id or ""
	local dir = r.dir .. "/" .. K.res
	-- A refresh request has no GET of its own: list them first.
	if not fs.isdir(dir .. "/" .. id) then fs.ls(dir) end
	local line = verb
	if #words > 0 then line ..= " " .. table.concat(words, " ") end
	local err = util.ctl(dir .. "/" .. id .. "/ctl", line)
	if err then ui.notify("error", "Could not " .. verb .. ": " .. err); return false end
	local c = card(r)
	local subj = ((if c then c.subj else id):gsub(" · .*", ""))
	ui.notify("success", if verb == "dismiss" then "Dismissed the refresh of " .. subj elseif verb == "deny" then "Denied " .. subj else "Approved " .. subj)
	util.poke(r.dir .. "/approval-requests/ctl", "refresh")
	invalidate("requests")
	return true
end

-- ---- The answer dialog ----

-- covers: whether a secret may be sent to host: an exact name, *, or
-- *.suffix for a name strictly beneath it.
local function covers(s: SavedSecret, host: string): boolean
	if table.find(s.hosts, host) or table.find(s.hosts, "*") then return true end
	local x = host
	while x:find(".", 1, true) do
		x = x:sub((x:find(".", 1, true) :: number) + 1)
		if table.find(s.hosts, "*." .. x) then return true end
	end
	return false
end

local function loadAnswer(r: Request): AnswerInfo
	local info: AnswerInfo = { secrets = {}, chain = {}, ca = nil }
	local o = r.dir .. "/approval-requests/" .. r.key .. "/" .. r.kind
	if r.kind == "credential" then
		local want: { string } = {}
		for _, p in r.parts do
			for _, rt in r.routes[p] or {} do
				for _, h in util.list(rt.hosts):split(", ") do if h ~= "" and not table.find(want, h) then table.insert(want, h) end end
			end
		end
		local all: { SavedSecret } = {}
		for _, id in fs.dirs(r.dir .. "/secrets") do
			local hosts: { string } = {}
			for _, rt in fs.dirs(r.dir .. "/secrets/" .. id .. "/routes") do
				for _, h in util.list(fs.field(r.dir .. "/secrets/" .. id .. "/routes/" .. rt .. "/hosts")):split(", ") do
					if h ~= "" and not table.find(hosts, h) then table.insert(hosts, h) end
				end
			end
			table.insert(all, { id = id, name = fs.field(r.dir .. "/secrets/" .. id .. "/name"), typ = fs.field(r.dir .. "/secrets/" .. id .. "/type"), hosts = hosts })
		end
		-- Those that may be sent everywhere it asks; the one named as the
		-- request names it first.
		local name = r.v.name or r.v.envName
		for pass = 1, 2 do
			for _, s in all do
				local ok = true
				for _, h in want do if not covers(s, h) then ok = false end end
				if ok and ((pass == 1) == (s.name == name)) then table.insert(info.secrets, s) end
			end
		end
	elseif r.kind == "trust" then
		local function cert(p: string): Cert
			return { isCA = fs.field(p .. "/isCA"), selfSigned = fs.field(p .. "/selfSigned"), sha256 = fs.field(p .. "/sha256"), spki = fs.field(p .. "/spkiSha256"), subject = fs.field(p .. "/subject") }
		end
		local ns = fs.dirs(o .. "/observedChain")
		table.sort(ns, function(a: string, b: string): boolean return (tonumber(a) or 0) < (tonumber(b) or 0) end)
		for _, n in ns do table.insert(info.chain, cert(o .. "/observedChain/" .. n)) end
		if fs.isdir(o .. "/suppliedCA") then info.ca = cert(o .. "/suppliedCA") end
	end
	return info
end

local function select(name: string, items: { { string } }, value: string, extra: { [string]: any }?): UiNode
	local ls: { string } = {}
	for _, it in items do table.insert(ls, it[1] .. "\t" .. it[2]) end
	local attrs: { [string]: any } = { items = table.concat(ls, "\n"), value = value }
	for k, x in extra or {} do attrs[k] = x end
	return ui.h("select", name, attrs)
end
local function field(name: string, label: string, desc: string?, kids: { UiNode }): UiNode
	return ui.h("field", name, if desc then { label = label, description = desc } else { label = label }, kids)
end

-- fillAnswer(n): the answer dialog (slot answer), for keys.answer's request.
function requests.fillAnswer(n: UiNode): UiNode
	local a = keys.answer.get()
	if not a then return n end
	local r = find(a.server, a.key)
	if not r then return n end
	local req = r :: Request
	local info = query("answer/" .. a.server .. "/" .. a.key, function(): AnswerInfo return loadAnswer(req) end)
	local function f(k: string): string return req.v[k] or "" end
	local box = data.title(req.server, f("sandboxId"))
	local asked = util.ago(f("createdAt"))
	local name = if f("name") ~= "" then f("name") else f("envName")
	local body: { UiNode } = {}
	local out: UiNode
	-- The form is made once what it offers has loaded: a field's value is
	-- the widget's after it's made, so it must start right.
	if not info then
		return ui.with(n, nil, {
			ui.h("div", "body", { style = "v-flex gap=12" }, { ui.h("text", "loading", { text = "Loading…", style = "text-sm text-color=muted-foreground" }) }),
		})
	end
	if req.kind == "credential" then
		out = ui.with(n, { title = "Credential request", description = ui.NONE, width = 660 })
		local what = if f("name") ~= "" and f("envName") ~= "" then f("name") .. " (" .. f("envName") .. ")" else name
		table.insert(body, ui.h("text", "ask", { text = "Discobox “" .. box .. "” asked for “" .. what .. "”.", style = "text-sm" }))
		table.insert(body, ui.h("text", "at", { text = "On " .. req.server .. (if asked ~= "" then " · asked " .. asked else "") .. (if f("ttlSeconds") ~= "" then " · for " .. util.dur(f("ttlSeconds")) else ""), style = "text-xs text-color=muted-foreground" }))
		for _, p in req.parts do
			local w = data.where(req, p)
			table.insert(body, ui.h("div", p, { style = "v-flex gap=2 px=10 py=8 rounded-md bg=muted" }, {
				ui.h("text", "h", { text = if p == "use" then "Access for this box, in " .. (if f("envName") ~= "" then f("envName") else "its variable") else "Access for its workers: to give it to the discoboxes it creates", style = "text-xs font-semibold" }),
				ui.h("text", "r", { text = if w ~= "" then w else "no routes named: the secret's own", style = "text-xs font-family=Hack" }),
			}))
		end
		if f("justification") ~= "" then table.insert(body, ui.h("text", "why", { text = "Purpose: " .. f("justification"), style = "text-xs text-color=muted-foreground" })) end
		local creds: { { string } } = {}
		for _, s in (if info then info.secrets else {}) do
			table.insert(creds, { s.id, s.name .. " · " .. (if #s.hosts > 0 then table.concat(s.hosts, ", ") else "sent nowhere") })
		end
		if #creds == 0 then creds = { { "-", if info then "No compatible saved credential: add one in Secrets" else "Loading…" } } end
		local asks = f("ttlSeconds") ~= ""
		local life = tonumber(f("ttlSeconds")) or 3600
		local lifes: { { string } } = {}
		if asks then table.insert(lifes, { tostring(life), util.dur(life) .. " · requested" }) end
		for _, p in { 900, 3600, 28800, 86400, 604800, 2592000 } do
			if not (p == life and asks) then table.insert(lifes, { tostring(p), util.dur(p) }) end
		end
		table.insert(lifes, { "0", "forever · within the secret's limit" })
		local form: { UiNode } = {
			field("cred", "Credential", "Approving gives the box a sentinel for it, never its value.", { select("in", creds, creds[1][1], { searchable = true }) }),
			field("life", "Lifetime", nil, { select("in", lifes, tostring(life)) }),
		}
		if table.find(req.parts, "use") then
			table.insert(form, field("bind", "Existing bindings", nil, { select("in", { { "replace", "Replace existing bindings" }, { "add", "Append to existing bindings" } }, a.binds) }))
		end
		for _, p in req.parts do
			table.insert(form, field(p, if p == "use" then "This box" else "Its workers", nil, {
				ui.h("div", "x", { style = "h-flex items-center gap=12" }, {
					ui.h("radio-group", "dec", { dir = "row", items = "approve\tApprove\ndeny\tDeny", value = "approve" }),
					select("scope", { { "routes", "Requested routes" }, { "hosts", "Requested hosts · any method and path" }, { "anywhere", "Anywhere · limited by credential scope" } }, "routes"),
				}),
			}))
		end
		table.insert(body, ui.h("form", "f", { labels = "side", ["label-width"] = 150 }, form))
		local e = ""
		if table.find(req.parts, "use") then
			e = if a.binds == "add" then "Approving adds these routes alongside the existing rules for “" .. name .. "” in this box." else "Approving replaces any existing rules for “" .. name .. "” in this box, across all variables."
		end
		if table.find(req.parts, "delegate") then e ..= (if e ~= "" then " " else "") .. "Approval replaces its workers' rules for " .. name .. "." end
		table.insert(body, ui.h("text", "effect", { text = e .. " An answer decides every part; Deny leaves the box as it is.", style = "text-xs text-color=muted-foreground" }))
	else
		local host = f("host")
		out = ui.with(n, { title = "Trust " .. host .. "?", description = "Trust is for this host and this box only, and always expires.", width = 600 })
		table.insert(body, ui.h("text", "ask", { text = "Discobox “" .. box .. "” asked to trust " .. host .. ".", style = "text-sm" }))
		table.insert(body, ui.h("text", "at", { text = "On " .. req.server .. (if asked ~= "" then " · asked " .. asked else ""), style = "text-xs text-color=muted-foreground" }))
		if f("justification") ~= "" then table.insert(body, ui.h("text", "why", { text = "Reason (box's words): " .. f("justification"), style = "text-xs text-color=muted-foreground" })) end
		-- The pins: the CA the agent supplied, each CA in the chain from its
		-- end, then the leaf's key. The default is the server's.
		local pins: { { string } } = {}
		local def = ""
		local chain: { Cert } = if info then info.chain else {}
		local ca = if info then info.ca else nil
		if ca and ca.sha256 ~= "" then table.insert(pins, { "ca:" .. ca.sha256, "Trust by the CA the agent supplied · " .. ca.subject }); def = "ca:" .. ca.sha256 end
		local subjects: { string } = {}
		for i = #chain, 1, -1 do
			local c = chain[i]
			table.insert(subjects, c.subject)
			if c.isCA == "true" then
				table.insert(pins, { "ca:" .. c.sha256, "Trust by its CA · " .. c.subject })
				if def == "" and c.selfSigned == "true" then def = "ca:" .. c.sha256 end
			end
		end
		if #chain > 0 then
			table.insert(pins, { "leaf-spki:" .. chain[1].spki, "Trust by its key · breaks when the host rotates its key" })
			if def == "" then def = "leaf-spki:" .. chain[1].spki end
		end
		if #pins == 0 then pins = { { "-", if info then "The host showed no certificate" else "Loading…" } }; def = "-" end
		if #subjects > 0 then table.insert(body, ui.h("text", "chain", { text = "It showed: " .. table.concat(subjects, " ← "), style = "text-xs font-family=Hack text-color=muted-foreground" })) end
		local g = tonumber(f("grantTTLSeconds")) or 0
		local durs: { { string } } = {}
		if g > 0 and g <= 2592000 and g ~= 3600 and g ~= 86400 and g ~= 604800 and g ~= 2592000 then table.insert(durs, { tostring(g), util.dur(g) .. " · asked" }) end
		for _, d in { { 3600, "1 hour" }, { 86400, "1 day" }, { 604800, "1 week" }, { 2592000, "1 month" } } do
			local secs, w = d[1] :: number, d[2] :: string
			table.insert(durs, { tostring(secs), w .. (if g == secs then " · asked" else "") })
		end
		table.insert(body, ui.h("form", "f", { labels = "side", ["label-width"] = 150 }, {
			field("pin", "Trust by", nil, { select("in", pins, def) }),
			field("dur", "Duration", nil, { select("in", durs, tostring(if g > 0 and g <= 2592000 then g else 3600)) }),
		}))
		table.insert(body, ui.h("text", "effect", { text = "This box may connect to " .. host .. " using this trust for the time chosen. Trust always expires. Deny leaves this host refused; other hosts and boxes are unaffected.", style = "text-xs text-color=muted-foreground" }))
	end
	return ui.with(out, nil, {
		ui.h("div", "body", { style = "v-flex gap=12" }, body),
		ui.h("div", "actions", { style = "h-flex justify-end gap=8 pt=8" }, {
			btn("cancel", "Cancel", "ans:cancel", { "outline" }), btn("deny", "Deny", "ans:deny", { "outline" }), btn("ok", "Approve", "ans:approve", { "primary" }),
		}),
	})
end

-- approve(r, binds): the words an approval sends, from the form, or nil
-- (and a notification) if it can't be sent. In a task.
local function approve(r: Request): { string }?
	local F = "over/answer/body/f"
	local function val(f: string): string return ui.value(F .. "/" .. f .. "/in") end
	if r.kind == "trust" then
		local kind, sha = val("pin"):match("^([^:]+):(.+)$")
		if not kind or kind == "-" then ui.notify("error", "The host showed no certificate to pin"); return nil end
		return { "approve", "pin.kind=" .. kind, "pin.sha256=" .. (sha :: string), "grantTTLSeconds=" .. val("dur") }
	end
	local function part(p: string, k: string): string return ui.value(F .. "/" .. p .. "/x/" .. k) end
	local any = false
	for _, p in r.parts do if part(p, "dec") == "approve" then any = true end end
	if not any then return { "deny" } end
	local sec = val("cred")
	if sec == "" or sec == "-" then ui.notify("error", "Pick a saved credential to approve with (add one in Secrets)"); return nil end
	local out = { "approve", "secretId=" .. sec }
	for _, p in r.parts do
		local d = part(p, "dec")
		table.insert(out, p .. ".decision=" .. d)
		if d == "approve" then
			table.insert(out, p .. ".ttlSeconds=" .. val("life"))
			table.insert(out, p .. ".scope=" .. part(p, "scope"))
		end
	end
	if table.find(r.parts, "use") and part("use", "dec") == "approve" then
		local as = val("bind")
		table.insert(out, "use.as=" .. as)
		-- Replacing: the box's own binding of another secret that delivers
		-- the variable now.
		if as == "replace" then
			for _, b in fs.dirs(r.dir .. "/secret-bindings") do
				local function f(x: string): string return fs.field(r.dir .. "/secret-bindings/" .. b .. "/" .. x) end
				if f("targetId") == r.v.sandboxId and f("targetKind") == "sandbox" and f("envVar") == r.v.envName and f("use") == "true" and f("adds") ~= "true" and f("secretId") ~= sec then
					table.insert(out, "use.replaces=" .. b)
				end
			end
		end
	end
	return out
end

-- ---- The value dialog ----

function requests.rotate(x: { mode: string, server: string, project: string, secret: string, request: string?, cause: string? })
	if x.mode == "refresh" and not fs.isdir(x.project .. "/approval-requests/refresh-" .. (x.request or "") .. "/refresh") then
		return ui.notify("info", "That request is no longer waiting")
	end
	if not fs.isdir(x.project .. "/secrets/" .. x.secret) then return ui.notify("error", "Its secret is gone") end
	if fs.field(x.project .. "/secrets/" .. x.secret .. "/type") == "oauth" then
		return ui.notify("warning", "Replacing an OAuth credential means its access token too: use the discobox CLI (discobox admin secret update)")
	end
	keys.rotate.set(x)
	ui.reset("over/rotate")
	ui.open("rotate")
end

function requests.fillRotate(n: UiNode): UiNode
	local r = keys.rotate.get()
	if not r then return n end
	local name = query("secretname/" .. r.project .. "/" .. r.secret, function(): string
		return fs.field(r.project .. "/secrets/" .. r.secret .. "/name")
	end) or r.secret
	local refresh = r.mode == "refresh"
	local out = ui.with(n, { title = (if refresh then "Refresh " else "Replace the value of ") .. name .. "?" })
	local why = if r.cause == "stale" then "its value is past the lifetime it was given" else "an upstream refused its value"
	ui.set(out, "d", { text = if refresh then "“" .. name .. "” on " .. r.server .. " needs a new value: " .. why .. "." else "A new value for “" .. name .. "” on " .. r.server .. "." })
	ui.set(out, "actions/dismiss", { style = { hidden = not refresh } })
	ui.set(out, "actions/ok", { label = if refresh then "Refresh" else "Replace" })
	return out
end

function requests.setup(openSecrets: () -> (), reloadSecrets: () -> ())
	ui.on("click", "nav/header/reqs/btn", function()
		invalidate("requests")
		ui.open("requests")
	end)
	ui.on("click", "#req:*", function(ev: UiEvent)
		local w = ev.key:split(":")
		local verb, srv, key = w[2] or "", w[3] or "", w[4] or ""
		if verb == "secrets" then ui.close("requests"); return openSecrets() end
		local r = find(srv, key)
		if not r then ui.notify("info", "That request is no longer waiting"); return invalidate("requests") end
		local req = r :: Request
		if verb == "answer" then
			keys.answer.set({ server = srv, key = key, binds = if req.add == "true" then "add" else "replace" })
			-- Made afresh: no field keeps what was picked for the last one.
			ui.reset("over/answer")
			ui.open("answer")
		elseif verb == "refresh" then
			requests.rotate({ mode = "refresh", server = srv, project = req.dir, secret = req.v.secretId or "", request = req.v.id, cause = req.v.cause })
		else
			decide(verb, req, {})
		end
	end)
	ui.on("change", "over/answer/body/f/bind/in", function(ev: UiEvent)
		local a = keys.answer.get()
		if a and ev.value then keys.answer.set({ server = a.server, key = a.key, binds = ev.value :: string }) end
	end)
	ui.on("click", "#ans:*", function(ev: UiEvent)
		local a = keys.answer.get()
		local r = if a then find(a.server, a.key) else nil
		if ev.key == "ans:cancel" or not r then return ui.close("answer") end
		local words: { string }? = { "deny" }
		if ev.key == "ans:approve" then words = approve(r :: Request) end
		if not words then return end
		local w = words :: { string }
		if decide(w[1], r :: Request, { table.unpack(w, 2) }) then ui.close("answer") end
	end)
	-- The value dialog: the value is read when it's sent (a Secret: it goes
	-- into the command and nowhere else), and the input cleared.
	local VALUE = "over/rotate/f/value/in"
	local function clear() ui.ctl("set " .. VALUE .. " value=''") end
	ui.on("close", "over/rotate", clear)
	ui.on("click", "#rot:*", function(ev: UiEvent)
		local r = keys.rotate.get()
		if ev.key == "rot:cancel" or not r then clear(); return ui.close("rotate") end
		local x = r :: { mode: string, server: string, project: string, secret: string, request: string?, cause: string? }
		if ev.key == "rot:dismiss" then
			clear()
			local req = find(x.server, "refresh-" .. (x.request or ""))
			if req and decide("dismiss", req, {}) then ui.close("rotate") end
			return
		end
		local secret = ui.secret(VALUE)
		clear()
		if ui.isEmpty(secret) then return ui.notify("warning", "Paste the new value first") end
		local ctl = x.project .. "/secrets/" .. x.secret .. "/ctl"
		local err = if x.mode == "refresh"
			then util.ctl(ctl, "refresh 'value={secret}' via=entered requestId=" .. (x.request or ""), secret)
			else util.ctl(ctl, "patch 'value.token={secret}'", secret)
		if err then return ui.notify("error", "Could not write the value: " .. err) end
		ui.close("rotate")
		if x.mode == "refresh" then
			ui.notify("success", "Refreshed the value")
			util.poke(x.project .. "/approval-requests/ctl", "refresh")
			invalidate("requests")
		else
			ui.notify("success", "Replaced the value")
		end
		if ui.isOpen("secrets") then reloadSecrets() end
	end)
end

return requests
