--!strict
-- doc: uitree's document format (core.md § Documents) and its one quoting
-- rule (§ Words and quoting).
--
-- A node is { type, name, words = {..}, props = Props, style = {..},
-- children = {..} }. Props keep the order they were set in, which is the
-- order the host prints them.

export type Props = { keys: { string }, map: { [string]: string } }
export type Node = {
	type: string,
	name: string,
	words: { string },
	props: Props,
	style: { string },
	children: { Node },
	layout: { string }?,
	-- set by the runtime:
	owned: boolean?,
	controlled: { [string]: boolean }?,
	slot: string?,
}

local doc = {}

-- ---- Props: an ordered map ----

function doc.props(): Props
	return { keys = {}, map = {} }
end
function doc.get(p: Props, k: string): string?
	return p.map[k]
end
function doc.set(p: Props, k: string, v: string)
	if p.map[k] == nil then table.insert(p.keys, k) end
	p.map[k] = v
end
function doc.del(p: Props, k: string)
	if p.map[k] == nil then return end
	p.map[k] = nil
	local i = table.find(p.keys, k)
	if i then table.remove(p.keys, i) end
end
function doc.copyProps(p: Props): Props
	return { keys = table.clone(p.keys), map = table.clone(p.map) }
end

function doc.clone(n: Node): Node
	local c: Node = {
		type = n.type, name = n.name, words = table.clone(n.words), props = doc.copyProps(n.props),
		style = table.clone(n.style), children = {}, layout = n.layout, owned = n.owned,
		controlled = n.controlled, slot = n.slot,
	}
	for _, k in n.children do table.insert(c.children, doc.clone(k)) end
	return c
end

-- ---- Words ----

-- tokenize(s): Plan 9 tokenize. Words are split on blanks; '…' quotes,
-- with '' for a quote, and can start mid-word (tooltip='a b'). Returns
-- { {t, q} }: the word, and whether any of it was quoted.
function doc.tokenize(s: string): { { t: string, q: boolean } }
	local out = {}
	local i, n = 1, #s
	while i <= n do
		while i <= n and (s:sub(i, i) == " " or s:sub(i, i) == "\t") do i += 1 end
		if i > n then break end
		local t, q = {}, false
		while i <= n do
			local c = s:sub(i, i)
			if c == " " or c == "\t" then break end
			if c == "'" then
				q = true
				i += 1
				while true do
					if i > n then error("unterminated quote") end
					local d = s:sub(i, i)
					if d == "'" then
						if s:sub(i + 1, i + 1) == "'" then
							table.insert(t, "'")
							i += 2
							continue
						end
						i += 1
						break
					end
					local j = s:find("'", i, true) or n + 1
					table.insert(t, s:sub(i, j - 1))
					i = j
				end
			else
				local j = s:find("[ \t']", i) or n + 1
				table.insert(t, s:sub(i, j - 1))
				i = j
			end
		end
		table.insert(out, { t = table.concat(t), q = q })
	end
	return out
end

-- quote(v): v as one word, quoted only if it must be.
function doc.quote(v: any): string
	local s = tostring(v)
	if s ~= "" and not s:find("[%s'=]") and s ~= ":" and s:sub(1, 2) ~= "<<" then return s end
	return "'" .. s:gsub("'", "''") .. "'"
end

export type Attrs = { words: { string }, props: Props, style: { string }, here: { { prop: string, tag: string } }, layout: { string } }

-- parseAttrs(toks): the words after TYPE NAME (or a set's PATH).
function doc.parseAttrs(toks: { { t: string, q: boolean } }): Attrs
	local a: Attrs = { words = {}, props = doc.props(), style = {}, here = {}, layout = {} }
	local inStyle = false
	for _, tk in toks do
		local t = tk.t
		if inStyle then
			table.insert(a.style, t)
		elseif t == ":" and not tk.q then
			inStyle = true
		else
			local eq = t:find("=", 1, true)
			if eq and eq > 1 then
				local k, v = t:sub(1, eq - 1), t:sub(eq + 1)
				table.insert(a.layout, "p " .. k)
				if v:match("^<<[%w_]+$") then
					table.insert(a.here, { prop = k, tag = v:sub(3) })
					doc.set(a.props, k, "")
				else
					doc.set(a.props, k, v)
				end
			else
				table.insert(a.words, t)
				table.insert(a.layout, "w " .. t)
			end
		end
	end
	return a
end

-- parse(text): a document's roots. Errors on a malformed one, with the line.
function doc.parse(text: string): { Node }
	local lines = text:split("\n")
	if lines[#lines] == "" then table.remove(lines) end
	local roots: { Node }, stack: { Node } = {}, {}
	local i = 1
	while i <= #lines do
		local line = lines[i]
		if line:match("^%s*$") then i += 1; continue end
		local ind = #(line:match("^ *") :: string)
		if ind % 2 == 1 then error(string.format("line %d: odd indent", i)) end
		local depth = ind // 2
		local ok, toks = pcall(doc.tokenize, line)
		if not ok then error(string.format("line %d: %s", i, tostring(toks))) end
		if #toks < 2 then error(string.format("line %d: want TYPE NAME", i)) end
		local rest = table.move(toks, 3, #toks, 1, {})
		local a = doc.parseAttrs(rest)
		local node: Node = { type = toks[1].t, name = toks[2].t, words = a.words, props = a.props, style = a.style, children = {}, layout = a.layout }
		for _, h in a.here do
			local body = {}
			i += 1
			while true do
				if i > #lines then error("no " .. h.tag .. " line ends " .. h.prop) end
				if lines[i] == h.tag then break end
				table.insert(body, lines[i])
				i += 1
			end
			doc.set(node.props, h.prop, table.concat(body, "\n"))
		end
		if depth == 0 then
			table.insert(roots, node)
			stack = { node }
		else
			if depth > #stack then error(string.format("line %d: indent skips a level", i)) end
			for k = #stack, depth + 1, -1 do stack[k] = nil end
			table.insert(stack[depth].children, node)
			table.insert(stack, node)
		end
		i += 1
	end
	return roots
end

-- attrs(words, props, style, layout): the words of a line after TYPE NAME
-- (two spaces between groups, as the host prints them), and the
-- here-value bodies that follow it. layout keeps a parsed line's order.
function doc.attrs(words: { string }, props: Props, style: { string }, layout: { string }?): (string, { string })
	local parts: { string }, bodies: { string } = {}, {}
	local order: { string } = {}
	local seen: { [string]: boolean } = {}
	for _, l in layout or {} do
		local x = l:sub(3)
		if (l:sub(1, 1) == "w" and table.find(words, x)) or (l:sub(1, 1) == "p" and props.map[x] ~= nil) then
			if not seen[l] then table.insert(order, l); seen[l] = true end
		end
	end
	for _, w in words do if not seen["w " .. w] then table.insert(order, "w " .. w); seen["w " .. w] = true end end
	for _, k in props.keys do if not seen["p " .. k] then table.insert(order, "p " .. k); seen["p " .. k] = true end end
	for _, l in order do
		local k = l:sub(3)
		if l:sub(1, 1) == "w" then
			table.insert(parts, k)
		else
			local v: string = props.map[k] or ""
			if v:find("\n", 1, true) then
				local tag: string, n: number = "END", 1
				local ls = v:split("\n")
				while table.find(ls, tag) do n += 1; tag = "END" .. n end
				table.insert(parts, k .. "=<<" .. tag)
				table.insert(bodies, v .. "\n" .. tag)
			else
				table.insert(parts, k .. "=" .. doc.quote(v))
			end
		end
	end
	if #style > 0 then table.insert(parts, ": " .. table.concat(style, " ")) end
	return table.concat(parts, "  "), bodies
end

function doc.serialize(node: Node, depth: number?): string
	local d = depth or 0
	local text, bodies = doc.attrs(node.words, node.props, node.style, node.layout)
	local out = { string.rep("  ", d) .. node.type .. " " .. node.name .. (text ~= "" and "  " .. text or "") }
	for _, b in bodies do table.insert(out, b) end
	local s = table.concat(out, "\n") .. "\n"
	for _, c in node.children do s ..= doc.serialize(c, d + 1) end
	return s
end

export type Event = { name: string, key: string, path: string, attrs: { [string]: string }, line: string, win: string?, seq: number?, value: string? }

-- parseEvent(line): an event line (core.md § Events).
function doc.parseEvent(line: string): Event
	local ok, toks = pcall(doc.tokenize, line)
	if not ok then toks = {} :: any; for w in line:gmatch("%S+") do table.insert(toks, { t = w, q = false }) end end
	local ev: Event = { name = toks[1] and toks[1].t or "", key = toks[2] and toks[2].t or "-", path = toks[3] and toks[3].t or "-", attrs = {}, line = line }
	for k = 4, #toks do
		local t = toks[k].t
		local eq = t:find("=", 1, true)
		if eq and eq > 1 then ev.attrs[t:sub(1, eq - 1)] = t:sub(eq + 1) end
	end
	ev.win = ev.attrs.win
	ev.seq = tonumber(ev.attrs.seq)
	ev.value = ev.attrs.value
	return ev
end

return doc
