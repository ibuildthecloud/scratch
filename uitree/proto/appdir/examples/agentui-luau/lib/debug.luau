--!strict
-- debug: the debug window, a file tree of the app's whole namespace (/:
-- the 9front root, $ui at /mnt/ui, dbx9p at /mnt/discobox). Opening a
-- folder lists it. agentui's bin/debug. Other windows aren't templated
-- yet, so this one is written directly; its events come to the same loop.

local debug = {}

type Row = { id: string, parent: string, label: string, dir: boolean }

local rows: { Row } = {}

local function list(dir: string): { Row }
	local out: { Row } = {}
	local es = table.clone(fs.ls(dir))
	table.sort(es, function(a: DirEntry, b: DirEntry): boolean
		if a.dir ~= b.dir then return a.dir end
		return a.name < b.name
	end)
	for _, e in es do
		table.insert(out, { id = (if dir == "/" then "" else dir) .. "/" .. e.name, parent = if dir == "/" then "-" else dir, label = e.name, dir = e.dir })
	end
	return out
end

local function write()
	local ls: { string } = {}
	for _, r in rows do
		table.insert(ls, r.id .. "\t" .. r.parent .. "\t" .. r.label .. "\ticon=" .. (if r.dir then "folder" else "file"))
		-- A folder not listed yet has a placeholder, so it can be opened.
		if r.dir then
			local listed = false
			for _, c in rows do if c.parent == r.id then listed = true; break end end
			if not listed then table.insert(ls, r.id .. "/…\t" .. r.id .. "\t…\tdisabled") end
		end
	end
	ui.write("win/debug/t/items", (if #ls > 0 then table.concat(ls, "\n") else "empty\t-\t(empty)") .. "\n")
end

function debug.setup()
	ui.on("click", "main/bar/debug", function()
		if ui.file("win/debug/type") then return ui.write("win/debug/ctl", "activate\n") end
		ui.write("ctl", "window debug title='Disco debug' size=560,760 pos=center\n")
		ui.write("win/debug/tree", "div root  : v-flex size-full bg=background\n"
			.. "  text head  text='The app''s namespace'  : text-xs text-color=muted-foreground px=10 py=6 flex-shrink-0\n"
			.. "  tree t  : flex-1 min-h=0 px=4\n")
		rows = list("/")
		write()
		ui.write("win/debug/ctl", "show\n")
	end)
	ui.on("expand", "t", function(ev: UiEvent)
		local id = ev.attrs.id
		if ev.value ~= "on" or not id then return end
		for _, r in rows do if r.parent == id then return end end
		for _, r in list(id :: string) do table.insert(rows, r) end
		write()
	end, { win = "debug" })
end

return debug
