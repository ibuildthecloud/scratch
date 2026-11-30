--!strict
-- model: the window the app wants, and the ctl lines that take the window
-- from what it has to that.
--
-- A model is { root = Node, over = { Node } }: the window's root and its
-- overlays. Paths are the window's: "." for the root, "a/b" below it,
-- "over/NAME" for an overlay.
--
-- Widget-owned props (a type's `mirror` props: what the user types,
-- picks, opens, drags) are set when a node is made, and after that only
-- if the node lists them in `controlled`.

local doc = require("doc")
type Node = doc.Node

local model = {}

local function join(p: string, n: string): string
	return p == "." and n or p .. "/" .. n
end
model.join = join

export type Model = { root: Node, over: { Node } }

function model.index(m: Model): { [string]: Node }
	local ix: { [string]: Node } = {}
	local function walk(n: Node, p: string)
		ix[p] = n
		for _, c in n.children do walk(c, join(p, c.name)) end
	end
	walk(m.root, ".")
	for _, o in m.over do walk(o, "over/" .. o.name) end
	return ix
end

function model.clone(m: Model): Model
	local o: { Node } = {}
	for _, x in m.over do table.insert(o, doc.clone(x)) end
	return { root = doc.clone(m.root), over = o }
end

-- without(m, p): m less the node at p (to make it again: reset).
function model.without(m: Model, p: string): Model
	local c = model.clone(m)
	local i = p:find("/[^/]*$")
	if p:match("^over/[^/]+$") then
		for k, o in c.over do
			if "over/" .. o.name == p then table.remove(c.over, k); break end
		end
	else
		local parent = model.index(c)[i and p:sub(1, i - 1) or "."]
		local name = i and p:sub(i + 1) or p
		if parent then
			for k, x in parent.children do
				if x.name == name then table.remove(parent.children, k); break end
			end
		end
	end
	return c
end

-- ---- Building nodes ----

-- NONE as a prop's value takes the prop away (back to its default).
local NONE = table.freeze({})
model.NONE = NONE

local function str(v: any): string
	if v == true then return "on" end
	if v == false then return "off" end
	return tostring(v)
end

-- apply(n, props): props laid over a node. Keys:
--	style = "words" | { words } | { word = bool }  (the last adds or
--		removes single words)
--	words = { bare words }   (variants, sizes, flags)
--	controlled = { prop }    widget-owned props the app controls
--	anything else: a prop. true/false are on/off; NONE removes it.
local function apply(n: Node, props: { [string]: any }?)
	if not props then return end
	local keys: { string } = {}
	for k in props do table.insert(keys, k) end
	table.sort(keys)
	for _, k in keys do
		local v: any = props[k]
		if k == "style" then
			if type(v) == "string" then
				n.style = (v :: string):split(" ")
				for i = #n.style, 1, -1 do if n.style[i] == "" then table.remove(n.style, i) end end
			elseif type(v) == "table" and #v > 0 then
				n.style = table.clone(v)
			elseif type(v) == "table" then
				local ws: { string } = {}
				for w in v do table.insert(ws, w) end
				table.sort(ws)
				for _, w in ws do
					local i = table.find(n.style, w)
					if i then table.remove(n.style, i) end
					if v[w] then table.insert(n.style, w) end
				end
			end
		elseif k == "words" then
			for _, w in v do if not table.find(n.words, w) then table.insert(n.words, w) end end
		elseif k == "controlled" then
			n.controlled = n.controlled or {}
			for _, p in v do (n.controlled :: any)[p] = true end
		elseif k == "slot" then
			-- a template's; not a prop
		else
			local i = table.find(n.words, k)
			if i then table.remove(n.words, i) end
			if v == NONE then doc.del(n.props, k) else doc.set(n.props, k, str(v)) end
		end
	end
end

-- h(type, name, props, children): a node. Children are an array (nil and
-- false entries skipped, nested arrays flattened).
function model.h(typ: string, name: any, props: { [string]: any }?, children: { any }?): Node
	local n: Node = { type = typ, name = tostring(name), words = {}, props = doc.props(), style = {}, children = {} }
	apply(n, props)
	local function add(list: { any })
		for _, c in list do
			if type(c) == "table" and c.type then table.insert(n.children, c)
			elseif type(c) == "table" then add(c) end
		end
	end
	if children then add(children) end
	return n
end

-- with(base, props, children): a copy of base (a template's node) with
-- props laid over it and children added after its own.
function model.with(base: Node, props: { [string]: any }?, children: { any }?): Node
	local n = doc.clone(base)
	apply(n, props)
	if children then
		local extra = model.h("div", "x", nil, children).children
		for _, c in extra do table.insert(n.children, c) end
	end
	return n
end

-- find(n, rel): the node at rel ("a/b") under n, or nil.
function model.find(n: Node, rel: string): Node?
	if rel == "" or rel == "." then return n end
	local cur: Node? = n
	for _, part in rel:split("/") do
		if not cur then return nil end
		local nxt = nil
		for _, c in (cur :: Node).children do if c.name == part then nxt = c; break end end
		cur = nxt
	end
	return cur
end

-- set(n, rel, props, children): props laid over the node at rel under n,
-- and children added to it, in place: n is a copy (from with). Returns n.
function model.set(n: Node, rel: string, props: { [string]: any }?, children: { any }?): Node
	local t = model.find(n, rel)
	if not t then error("set: no " .. rel .. " under " .. n.name) end
	apply(t :: Node, props)
	if children then
		for _, c in model.h("div", "x", nil, children).children do table.insert((t :: Node).children, c) end
	end
	return n
end

-- ---- Templates ----

-- slots(t): the slot names in a template, and its nodes without the
-- slot prop (which uitree doesn't know): a slot node gets .slot.
function model.markSlots(n: Node)
	local s = doc.get(n.props, "slot")
	if s then
		n.slot = s
		doc.del(n.props, "slot")
		if n.layout then
			local i = table.find(n.layout, "p slot")
			if i then table.remove(n.layout, i) end
		end
	end
	for _, c in n.children do model.markSlots(c) end
end

-- compose(t, fill): the template t with each slot node replaced by
-- fill(name, node) (a node, or nil to leave it as it is). A slot's result
-- is composed too, for slots inside it.
function model.compose(t: Model, fill: (string, Node) -> Node?): Model
	local function walk(n: Node): Node
		local out = n
		if n.slot then
			local r = fill(n.slot, n)
			if r then out = r end
		end
		-- A copy: the template, and a slot's (cached) result, stay as they are.
		local kids: { Node } = {}
		for _, c in out.children do table.insert(kids, walk(c)) end
		local c = table.clone(out)
		c.children = kids
		return c
	end
	local over: { Node } = {}
	for _, o in t.over do table.insert(over, walk(o)) end
	return { root = walk(t.root), over = over }
end

-- ---- The diff ----

export type Types = (string) -> { defaults: { [string]: string }, flags: { [string]: boolean }, mirror: { [string]: boolean } }

-- diff(a, b, types): the ctl lines from what the window has (a) to what
-- the app wants (b). A prop that goes away goes back to its default; a
-- bare word that goes away goes off if it's a flag, and otherwise the
-- node is made again.
function model.diff(a: Model, b: Model, types: Types): { string }
	local out: { string } = {}
	local function line(verb: string, path: string, typ: string?, words: { string }, props: doc.Props, style: { string }?)
		local text, bodies = doc.attrs(words, props, style or {}, nil)
		local s = verb .. " " .. (typ and typ .. " " or "") .. path .. (text ~= "" and "  " .. text or "")
		if style and #style == 0 and verb == "set" then s ..= "  :" end
		if #bodies > 0 then s ..= "\n" .. table.concat(bodies, "\n") end
		table.insert(out, s)
	end
	local function make(path: string, n: Node)
		-- order waits for the children it names.
		local props = doc.copyProps(n.props)
		local order = doc.get(props, "order")
		doc.del(props, "order")
		line("new", path, n.type, n.words, props, n.style)
		for _, c in n.children do make(join(path, c.name), c) end
		if order then table.insert(out, "set " .. path .. "  order=" .. doc.quote(order)) end
	end
	local node: (string, Node, Node) -> boolean
	node = function(path: string, x: Node, y: Node): boolean
		local t = types(y.type)
		local mine = function(k: string): boolean
			return not t.mirror[k] or (y.controlled ~= nil and y.controlled[k] == true)
		end
		local words: { string }, props = {}, doc.props()
		for _, w in x.words do
			if not table.find(y.words, w) and doc.get(y.props, w) == nil then
				if not t.flags[w] then return false end
				doc.set(props, w, "off")
			end
		end
		for _, w in y.words do if not table.find(x.words, w) then table.insert(words, w) end end
		for _, k in y.props.keys do
			local v = y.props.map[k]
			if x.props.map[k] ~= v and k ~= "order" and mine(k) then doc.set(props, k, v) end
		end
		for _, k in x.props.keys do
			if y.props.map[k] == nil and not table.find(y.words, k) and mine(k) then doc.set(props, k, t.defaults[k] or "") end
		end
		local style = nil
		if table.concat(x.style, " ") ~= table.concat(y.style, " ") then style = y.style end
		local xs: { [string]: Node }, ys: { [string]: Node } = {}, {}
		for _, c in x.children do xs[c.name] = c end
		for _, c in y.children do ys[c.name] = c end
		for _, c in x.children do
			if not ys[c.name] then table.insert(out, "delete " .. join(path, c.name)) end
		end
		local added: boolean, remade: { [string]: boolean } = false, {}
		for _, c in y.children do
			local p, o = join(path, c.name), xs[c.name]
			if not o then
				make(p, c)
				added = true
			elseif o.type ~= c.type or not node(p, o, c) then
				table.insert(out, "delete " .. p)
				make(p, c)
				added = true
				remade[c.name] = true
			end
		end
		if #words > 0 or #props.keys > 0 or style then line("set", path, nil, words, props, style) end
		-- The order: what the host has after the deletes and news (news
		-- append), against what's wanted.
		local yo = doc.get(y.props, "order")
		if yo then
			if yo ~= doc.get(x.props, "order") or added then table.insert(out, "set " .. path .. "  order=" .. doc.quote(yo)) end
		else
			local want: { string }, got: { string } = {}, {}
			for _, c in y.children do table.insert(want, c.name) end
			for _, c in x.children do if ys[c.name] and not remade[c.name] then table.insert(got, c.name) end end
			for _, c in y.children do if not xs[c.name] or remade[c.name] then table.insert(got, c.name) end end
			local w = table.concat(want, " ")
			if table.concat(got, " ") ~= w or (doc.get(x.props, "order") and not yo) then
				table.insert(out, "set " .. path .. "  order=" .. doc.quote(w))
			end
		end
		return true
	end
	if not node(".", a.root, b.root) then table.insert(out, "# the root's words changed: restart to apply") end
	local xo: { [string]: Node }, yo: { [string]: Node } = {}, {}
	for _, o in a.over do xo[o.name] = o end
	for _, o in b.over do yo[o.name] = o end
	for _, o in a.over do if not yo[o.name] then table.insert(out, "delete over/" .. o.name) end end
	for _, o in b.over do
		local p, x = "over/" .. o.name, xo[o.name]
		if not x then
			make(p, o)
		elseif x.type ~= o.type or not node(p, x, o) then
			table.insert(out, "delete " .. p)
			make(p, o)
		end
	end
	return out
end

return model
