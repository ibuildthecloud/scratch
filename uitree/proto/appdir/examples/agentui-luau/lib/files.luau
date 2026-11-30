--!strict
-- files: the file tree (part of slot split): the picked sandbox's sources,
-- each a top-level folder, and every folder opened listed under it;
-- uploading into it (dropped files, or picked from Downloads: slot
-- upload) and downloading from it. agentui's bin/files, bin/dirtree,
-- bin/folderof, bin/putfiles, bin/upload and the files handlers.
--
-- The rows are a projection: the sources (query sources/…), and for each
-- folder in session/files/opened its listing (query dir:PATH). An ID is
-- the Plan 9 path of what the row stands for.

local T = require("lib/types")
local keys = require("lib/keys")
local data = require("lib/data")
type FileRow = T.FileRow

local LIST = "main/split/files/list"
local DL = "/mnt/downloads"
local files = {}

local function sortEntries(es: { DirEntry }): { DirEntry }
	local out = table.clone(es)
	table.sort(out, function(a: DirEntry, b: DirEntry): boolean
		if a.dir ~= b.dir then return a.dir end
		return a.name < b.name
	end)
	return out
end

local function listing(path: string): { DirEntry }?
	return query("dir:" .. path, function(): { DirEntry } return sortEntries(fs.ls(path)) end)
end

-- The picked sandbox's sources, primary first: top-level rows.
local function loadSources(dir: string): { FileRow }
	type Src = { slug: string, path: string, primary: boolean, at: string }
	local srcs: { Src } = {}
	for _, slug in fs.dirs(dir .. "/sources") do
		local p = dir .. "/sources/" .. slug
		if fs.isdir(p .. "/files") then
			table.insert(srcs, { slug = slug, path = p, primary = fs.field(p .. "/primary") == "true", at = fs.field(p .. "/directory") })
		end
	end
	table.sort(srcs, function(a: Src, b: Src): boolean
		if a.primary ~= b.primary then return a.primary end
		return a.path > b.path
	end)
	local out: { FileRow } = {}
	for _, s in srcs do table.insert(out, { id = s.path .. "/files", parent = "-", label = s.slug .. "  " .. s.at, icon = "folder" }) end
	return out
end

local function message(text: string): { FileRow }
	return { { id = "msg", parent = "-", label = text, icon = "info" } }
end

-- rows(): the tree's rows now.
function files.rows(): { FileRow }
	local sel, s = keys.selected.get(), data.sel()
	if not sel then return message("Select a sandbox") end
	if not s then return message("Loading…") end
	if s.gone then return message("Sandbox gone") end
	-- Listing a sandbox's files may wake it: only a running one is listed.
	if s.display ~= "running" then return message("Sandbox is " .. s.display .. ": files show while it runs") end
	local dir = s.dir
	local top = query("sources:" .. dir, function(): { FileRow } return loadSources(dir) end)
	if not top then return message("Loading…") end
	if #top == 0 then return message("The sandbox has no sources") end
	local opened = keys.opened.get()
	local out: { FileRow } = {}
	local function folder(id: string, depth: number)
		local es = if table.find(opened, id) then listing(id) else nil
		if not es then
			table.insert(out, { id = id .. "/…", parent = id, label = "…", disabled = true })
			return
		end
		for _, e in es :: { DirEntry } do
			local cid = id .. "/" .. e.name
			table.insert(out, { id = cid, parent = id, label = e.name, icon = if e.dir then "folder" else "file" })
			if e.dir and depth < 32 then folder(cid, depth + 1) end
		end
	end
	for _, r in top do
		table.insert(out, r)
		folder(r.id, 0)
	end
	return out
end

local function line(r: FileRow): string
	return r.id .. "\t" .. r.parent .. "\t" .. r.label .. "\t" .. (if r.disabled then "disabled" else "icon=" .. (r.icon or "file"))
end

-- fill(out): the tree's rows, into the split (out).
function files.fill(out: UiNode)
	local ls: { string } = {}
	for _, r in files.rows() do table.insert(ls, line(r)) end
	ui.set(out, "files/list", { items = table.concat(ls, "\n") })
end

-- load(): the sources and listings, read again (the pane opened, or
-- another sandbox).
function files.load()
	invalidate("sources:")
	invalidate("dir:")
end

local function rowOf(id: string): FileRow?
	for _, r in files.rows() do if r.id == id then return r end end
	return nil
end
-- folderOf(id): the folder a row stands for: itself, or a file's folder.
local function folderOf(id: string): string?
	local r = rowOf(id)
	if not r then return nil end
	if r.icon == "folder" then return r.id end
	return if r.parent ~= "-" then r.parent else nil
end
local function inBox(dir: string?): boolean
	return dir ~= nil and (dir :: string):match("^/mnt/discobox/.*/files$") ~= nil or (dir ~= nil and (dir :: string):match("^/mnt/discobox/.*/files/") ~= nil)
end
local function labelOf(id: string): string
	local r = rowOf(id)
	return if r then (r.label:match("^(.-)  ") or r.label) else id
end

-- copy(src, dir, name): src (a file or folder) into dir as name, never
-- over anything: a taken name becomes "name (1).ext", …. Each file is one
-- write (dbx9p PUTs a file when it's closed). In a task.
local function copy(src: string, dir: string, name: string): string?
	if name == "" or name == "." or name == ".." or name:find("/", 1, true) then return nil end
	local ext = name:match("(%.[^.]*)$")
	if ext and #ext == #name then ext = nil end
	local base = if ext then name:sub(1, #name - #ext) else name
	local fresh = name
	local n = 0
	while fs.stat(dir .. "/" .. fresh) do
		n += 1
		if n >= 1000 then return nil end
		fresh = base .. " (" .. n .. ")" .. (ext or "")
	end
	local put: (string, string) -> boolean
	put = function(s: string, d: string): boolean
		local st = fs.stat(s)
		if not st then return false end
		if st.dir then
			if not fs.mkdir(d) then return false end
			for _, e in fs.ls(s) do
				if not put(s .. "/" .. e.name, d .. "/" .. e.name) then return false end
			end
			return true
		end
		local body = fs.read(s)
		if not body then return false end
		return (fs.write(d, body))
	end
	if not put(src, dir .. "/" .. fresh) then return nil end
	return fresh
end

type Src = { path: string, name: string, release: string? }

-- putFiles(dir, srcs): each into dir; then dir is listed again, opened,
-- and the last one picked. In a task.
local function putFiles(dir: string, srcs: { Src })
	local ok: { string }, bad: { string } = {}, {}
	for _, s in srcs do
		local got = copy(s.path, dir, s.name)
		if got then table.insert(ok, got) else table.insert(bad, s.name) end
		if s.release then ui.write(s.release .. "/ctl", "release\n") end
	end
	-- Listed again now (the query made if it wasn't), so the new rows are
	-- there to open and pick.
	listing(dir)
	reload("dir:" .. dir)
	local opened = table.clone(keys.opened.get())
	if not table.find(opened, dir) then table.insert(opened, dir); keys.opened.set(opened) end
	if #ok > 0 then
		local last = ok[#ok]
		local e = (ui.file("win/main/" .. LIST .. "/expanded") or "")
		if not e:find(dir, 1, true) then ui.ctl("set " .. LIST .. " expanded=" .. ui.quote((e .. " " .. dir):match("^%s*(.-)%s*$") or dir)) end
		if not last:find(" ", 1, true) then ui.ctl("set " .. LIST .. " value=" .. ui.quote(dir .. "/" .. last)) end
		ui.notify("success", if #ok == 1 then "Uploaded " .. ok[1] .. " to " .. labelOf(dir) else "Uploaded " .. #ok .. " files to " .. labelOf(dir))
	end
	if #bad > 0 then ui.notify("error", "Couldn't upload " .. table.concat(bad, " ") .. " (see .appdir.log)") end
end

-- The upload dialog (slot upload): the files in Downloads, newest first.
local function downloads(): { string }
	return query("downloads", function(): { string }
		type F = { name: string, t: number }
		local fsl: { F } = {}
		for _, e in fs.ls(DL) do
			if not e.dir then
				local st = fs.stat(DL .. "/" .. e.name)
				table.insert(fsl, { name = e.name, t = if st then st.mtime else 0 })
			end
		end
		table.sort(fsl, function(a: F, b: F): boolean return a.t > b.t end)
		local out: { string } = {}
		for _, f in fsl do table.insert(out, f.name) end
		return out
	end) or {}
end

function files.fillUpload(n: UiNode): UiNode
	local out = ui.with(n)
	local u = keys.upload.get()
	ui.set(out, "into", { text = if u then u.into else "" })
	local items: { string } = {}
	if u then
		for i, name in downloads() do table.insert(items, i .. "\t" .. name .. "\ticon=file") end
	end
	ui.set(out, "picks", { items = table.concat(items, "\n") })
	return out
end

local function uploadPicked(ids: { string })
	local u = keys.upload.get()
	if not u then return end
	if #ids == 0 then return ui.notify("info", "Pick files to upload") end
	local names = downloads()
	local srcs: { Src } = {}
	for _, i in ids do
		local name = names[tonumber(i) or 0]
		if name then table.insert(srcs, { path = DL .. "/" .. name, name = name, release = nil }) end
	end
	ui.close("upload")
	local dir = u.dir
	-- Beside this handler: the dialog closes first.
	soon("upload " .. dir, function() putFiles(dir, srcs) end)
end

function files.setup()
	ui.on("expand", LIST, function(ev: UiEvent)
		local id = ev.attrs.id
		if ev.value ~= "on" or not id then return end
		local opened = table.clone(keys.opened.get())
		if not table.find(opened, id) then table.insert(opened, id); keys.opened.set(opened) end
	end)
	-- Download: the picked file into the host's Downloads.
	ui.on("click", "main/split/files/bar/download", function()
		local id = ui.value(LIST)
		if not inBox(id) then return ui.notify("info", "Select a file to download") end
		if not fs.isdir(DL) then return ui.notify("error", "No Downloads folder: see the app's mounts file") end
		if fs.isdir(id) then return ui.notify("info", "Select a file: folders aren't downloaded") end
		local name = id:match("([^/]+)$") or id
		local got = copy(id, DL, name)
		if got then ui.notify("success", "Downloaded " .. got .. " to Downloads")
		else ui.notify("error", "Couldn't download " .. name) end
	end)
	-- Upload: pick from Downloads into the picked folder (a file's folder).
	ui.on("click", "main/split/files/bar/upload", function()
		local id = ui.value(LIST)
		local dir = if id ~= "" then folderOf(id) else nil
		if not dir or not inBox(dir) then return ui.notify("info", "Select a folder in Files to upload into") end
		if not fs.isdir(DL) then return ui.notify("error", "No Downloads folder: see the app's mounts file") end
		keys.upload.set({ dir = dir, into = "Into " .. labelOf(dir) })
		invalidate("downloads")
		ui.reset("over/upload")
		ui.open("upload")
	end)
	ui.on("click", "#upload:cancel", function() ui.close("upload") end)
	ui.on("click", "#upload:go", function()
		local ids: { string } = {}
		for w in ui.value("over/upload/picks"):gmatch("%S+") do table.insert(ids, w) end
		uploadPicked(ids)
	end)
	ui.on("open", "over/upload/picks", function(ev: UiEvent)
		uploadPicked({ ev.attrs.id or "" })
	end)
	-- Files dropped from the OS onto a folder: answered first, then copied.
	ui.on("drop", LIST, function(ev: UiEvent)
		local seq = ev.attrs.seq or ""
		local function refuse(why: string?)
			ui.verb(LIST, "refuse seq=" .. seq)
			if why then ui.notify("warning", why) end
		end
		if not (ev.attrs.types or ""):find("file", 1, true) then return refuse(nil) end
		local dir = ev.attrs.item
		if not dir or not inBox(dir) or not fs.isdir(dir) then return refuse("Drop files onto a folder") end
		local items = "/mnt/ui/drag/" .. (ev.attrs.drag or "") .. "/item"
		local srcs: { Src } = {}
		for _, i in fs.dirs(items) do
			local h = (fs.read(items .. "/" .. i .. "/file") or ""):match("^%s*(%S+)")
			if h then
				local f = "/mnt/ui/" .. h
				local name = (fs.read(f .. "/name") or ""):match("^([^\n]*)") or ""
				table.insert(srcs, { path = if fs.isdir(f .. "/dir") then f .. "/dir" else f .. "/data", name = name, release = h })
			end
		end
		if #srcs == 0 then return refuse(nil) end
		ui.verb(LIST, "accept seq=" .. seq .. " op=copy")
		-- The drop is answered first; the copy can take as long as it takes.
		local d = dir :: string
		soon("drop " .. seq, function() putFiles(d, srcs) end)
	end)
end

return files
