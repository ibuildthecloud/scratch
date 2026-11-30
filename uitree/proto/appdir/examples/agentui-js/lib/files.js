// files.js: the file tree (main/split/files/list): the picked sandbox's
// sources, each a top-level folder listed as it's opened; uploading into
// it (dropped files, or picked from the host's Downloads) and downloading
// from it. bin/files, bin/dirtree, bin/folderof, bin/putfiles, bin/upload
// and the files handlers in agentui.
//
// data.files is the tree's rows: { id, parent, label, icon, disabled }.
// An ID is a Plan 9 path (/mnt/discobox/…/files/x), as the app's
// namespace has it; app.root + ID is where this process reads it.
import fs from "node:fs";

const T = "main/split/files/list";
const DL = "/mnt/downloads";

// listing(dir): DIR's entries, folders first, by name.
function listing(full) {
	let es;
	try { es = fs.readdirSync(full, { withFileTypes: true }); } catch { return []; }
	const out = es.map((e) => {
		let d = e.isDirectory();
		if (!d && !e.isFile()) { try { d = fs.statSync(full + "/" + e.name).isDirectory(); } catch {} }
		return { name: e.name, dir: d };
	});
	return out.sort((a, b) => (a.dir === b.dir ? (a.name < b.name ? -1 : a.name > b.name ? 1 : 0) : a.dir ? -1 : 1));
}

// rows(dir, entries, top): the rows for DIR's entries; a folder gets a
// placeholder child (ID/…, disabled), so it can be opened before it's
// listed.
function rows(dir, entries, top) {
	const out = [];
	for (const e of entries) {
		const id = (dir === "/" ? "" : dir) + "/" + e.name;
		const parent = top ? "-" : dir;
		if (e.dir) out.push({ id, parent, label: e.name, icon: "folder" }, { id: id + "/…", parent: id, label: "…", disabled: true });
		else out.push({ id, parent, label: e.name, icon: "file" });
	}
	return out;
}

// merge(items, dir, fresh): DIR listed again: its old children go (those
// still there come back, in the listing's order), a gone one with all
// under it; a folder still there keeps its rows (so not its placeholder).
function merge(items, dir, fresh) {
	const isNew = new Set(fresh.map((r) => r.id));
	const had = new Set(), gone = new Set();
	const kept = [];
	for (const r of items) {
		if (r.parent === dir) { (isNew.has(r.id) ? had : gone).add(r.id); continue; }
		if (gone.has(r.parent)) { gone.add(r.id); continue; }
		kept.push(r);
	}
	return [...kept, ...fresh.filter((r) => !(r.parent !== dir && had.has(r.parent)))];
}

// The tree's items file: ID PARENT LABEL [icon=…|disabled], tab-separated.
const line = (r) => [r.id, r.parent, r.label, r.disabled ? "disabled" : `icon=${r.icon}`].join("\t");

export default (app, u) => {
	app.bind(T, () => {
		const it = app.data.files || [];
		return { items: it.length ? it.map(line).join("\n") : "msg\t-\tSelect a sandbox\ticon=info" };
	});
	const closeAll = () => { try { fs.writeFileSync(`${app.win}/${T}/expanded`, "\n"); } catch {} };
	const say = (text) => { closeAll(); app.data.files = [{ id: "msg", parent: "-", label: text, icon: "info" }]; };

	// load(): the picked sandbox's sources. Listing files may wake a
	// sandbox, so only a running one is listed.
	function load() {
		const sel = app.state.selected, s = app.data.sel;
		if (!sel) return say("Select a sandbox");
		if (!s || s.gone || !s.dir) return say("Sandbox gone");
		if (s.display !== "running") return say(`Sandbox is ${s.display}: files show while it runs`);
		const srcs = u.dirs(`${s.dir}/sources`).filter((n) => app.isDir(`${s.dir}/sources/${n}/files`))
			.map((n) => ({ slug: n, path: `${s.dir}/sources/${n}`, primary: app.read(`${s.dir}/sources/${n}/primary`) === "true", dir: app.read(`${s.dir}/sources/${n}/directory`) || "" }))
			.sort((a, b) => (a.primary === b.primary ? (b.path > a.path ? 1 : -1) : a.primary ? -1 : 1));
		if (!srcs.length) return say("The sandbox has no sources");
		closeAll();
		const rs = [];
		for (const x of srcs) {
			const id = x.path.slice(app.root.length) + "/files";
			rs.push({ id, parent: "-", label: `${x.slug}  ${x.dir}`, icon: "folder" }, { id: id + "/…", parent: id, label: "…", disabled: true });
		}
		app.data.files = rs;
	}

	// list(dir): a folder listed (again) into the tree.
	function list(dir) {
		app.data.files = merge(app.data.files || [], dir, rows(dir, listing(app.root + dir), false));
	}

	app.on("expand", T, (ev) => {
		const id = ev.attrs.id;
		if (ev.value === "on" && (app.data.files || []).some((r) => r.id === id + "/…")) list(id);
	});

	// The folder a row stands for: itself, or its parent for a file.
	function folderOf(id) {
		const r = (app.data.files || []).find((x) => x.id === id);
		if (!r) return null;
		if (r.icon === "folder") return r.id;
		return r.parent !== "-" ? r.parent : null;
	}
	const inBox = (dir) => !!dir && /^\/mnt\/discobox\/.*\/files(\/|$)/.test(dir);
	const labelOf = (id) => { const r = (app.data.files || []).find((x) => x.id === id); return r ? r.label.split("  ")[0] : id; };

	// copy(src, dir, name): src (a file or folder, full path) into dir as
	// name, never over anything: a taken name becomes "name (1).ext", ….
	// Each file is one write (dbx9p PUTs a file when it's closed).
	async function copy(src, dir, name) {
		if (!name || name === "." || name === ".." || name.includes("/")) throw new Error("bad name: " + name);
		const full = app.root + dir;
		let n = 0, fresh = name;
		const ext = name.lastIndexOf(".") > 0 ? name.slice(name.lastIndexOf(".")) : "";
		const base = ext ? name.slice(0, -ext.length) : name;
		while (fs.existsSync(`${full}/${fresh}`)) {
			if (++n >= 1000) throw new Error("no free name for " + name);
			fresh = `${base} (${n})${ext}`;
		}
		const put = async (s, d) => {
			if (fs.statSync(s).isDirectory()) {
				await fs.promises.mkdir(d);
				for (const e of await fs.promises.readdir(s)) await put(`${s}/${e}`, `${d}/${e}`);
			} else await fs.promises.writeFile(d, await fs.promises.readFile(s));
		};
		await put(src, `${full}/${fresh}`);
		return fresh;
	}

	// putFiles(dir, srcs): each { full, name, release } into dir, beside
	// the loop; then dir is listed again, opened, and the last one picked.
	function putFiles(dir, srcs) {
		(async () => {
			const ok = [], bad = [];
			for (const s of srcs) {
				try { ok.push(await copy(s.full, dir, s.name)); }
				catch (e) { bad.push(s.name); app.log("upload:", s.name, e.message); }
				if (s.release) { try { app.write(`${app.ui}/${s.release}/ctl`, "release\n"); } catch {} }
			}
			app.soon("files " + dir, () => {
				list(dir);
				// (app.write and app.ctl write the new rows first.)
				if (ok.length) {
					const e = (app.read(`${app.win}/${T}/expanded`) || "").split(/\s+/).filter(Boolean);
					if (!e.includes(dir)) app.write(`${app.win}/${T}/expanded`, [...e, dir].join(" ") + "\n");
					const last = ok[ok.length - 1];
					if (!last.includes(" ")) app.ctl(`set ${T} value=${app.quote(dir + "/" + last)}`);
					u.notify("success", ok.length === 1 ? `Uploaded ${ok[0]} to ${labelOf(dir)}` : `Uploaded ${ok.length} files to ${labelOf(dir)}`);
				}
				if (bad.length) u.notify("error", `Couldn't upload ${bad.join(" ")} (see .appdir.log)`);
			});
		})();
	}

	// Download: the picked file into the host's Downloads.
	app.on("click", "main/split/files/bar/download", () => {
		const id = u.value(T);
		if (!inBox(id)) return u.notify("info", "Select a file to download");
		if (!app.isDir(app.root + DL)) return u.notify("error", "No Downloads folder: see the app's mounts file");
		if (app.isDir(app.root + id)) return u.notify("info", "Select a file: folders aren't downloaded");
		const name = id.split("/").pop();
		copy(app.root + id, DL, name)
			.then((n) => app.soon("dl " + id, () => u.notify("success", `Downloaded ${n} to Downloads`)))
			.catch((e) => { app.log("download:", e.message); app.soon("dl " + id, () => u.notify("error", `Couldn't download ${name} (see .appdir.log)`)); });
	});

	// Upload: pick files from Downloads (newest first) into the folder
	// picked in the tree (a file's own folder).
	app.on("click", "main/split/files/bar/upload", () => {
		const id = u.value(T);
		const dir = id ? folderOf(id) : null;
		if (!inBox(dir)) return u.notify("info", "Select a folder in Files to upload into");
		if (!app.isDir(app.root + DL)) return u.notify("error", "No Downloads folder: see the app's mounts file");
		const names = listing(app.root + DL).filter((e) => !e.dir)
			.map((e) => ({ name: e.name, t: (() => { try { return fs.statSync(`${app.root}${DL}/${e.name}`).mtimeMs; } catch { return 0; } })() }))
			.sort((a, b) => b.t - a.t).map((e) => e.name);
		app.data.upload = { dir, names, into: `Into ${labelOf(dir)}` };
		app.reset("over/upload");
		u.open("upload");
	});
	app.bind("over/upload/into", () => ({ text: (app.data.upload || {}).into || "" }));
	app.bind("over/upload/picks", () => ({ items: ((app.data.upload || {}).names || []).map((n, i) => `${i + 1}\t${n}\ticon=file`).join("\n") }));
	function uploadPicked(ids) {
		const up = app.data.upload;
		if (!up) return;
		if (!ids.length) return u.notify("info", "Pick files to upload");
		const srcs = ids.map((i) => up.names[Number(i) - 1]).filter(Boolean).map((n) => ({ full: `${app.root}${DL}/${n}`, name: n }));
		u.close("upload");
		putFiles(up.dir, srcs);
	}
	app.on("click", "#upload:cancel", () => u.close("upload"));
	app.on("click", "#upload:go", () => uploadPicked(u.value("over/upload/picks").split(/\s+/).filter(Boolean)));
	app.on("open", "over/upload/picks", (ev) => uploadPicked([ev.attrs.id]));

	// Files dropped from the OS onto a folder of the tree (item=): the drop
	// is answered first, then copied beside the loop.
	app.on("drop", T, (ev) => {
		const node = T;
		const refuse = (why) => { app.verb(node, `refuse seq=${ev.attrs.seq}`); if (why) u.notify("warning", why); };
		if (!(ev.attrs.types || "").includes("file")) return refuse();
		const dir = ev.attrs.item;
		if (!dir || !inBox(dir) || !app.isDir(app.root + dir)) return refuse("Drop files onto a folder");
		const items = `${app.ui}/drag/${ev.attrs.drag}/item`;
		const hs = app.ls(items).map((i) => app.read(`${items}/${i}/file`)).filter(Boolean);
		if (!hs.length) return refuse();
		app.verb(node, `accept seq=${ev.attrs.seq} op=copy`);
		putFiles(dir, hs.map((hd) => {
			const f = `${app.ui}/${hd}`;
			return { full: app.isDir(`${f}/dir`) ? `${f}/dir` : `${f}/data`, name: (app.read(`${f}/name`) || "").split("\n")[0], release: hd };
		}));
	});

	// The debug window's tree: the whole namespace, the same way.
	return { load, listing, rows, merge, line };
};
