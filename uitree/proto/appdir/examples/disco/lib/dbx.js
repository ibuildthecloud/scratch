// dbx.js: discobox, from dbx9p (mounted at /mnt/discobox; see mounts),
// into app.data:
//
//	data.rows	{ SERVER: [row] }: every sandbox of each server's default
//			project, from its index
//	data.sel	the selected sandbox: { display, tags, term }, where
//			term is its primary terminal exec ({ path, status })
//
// load*() read dbx9p and set data; follow() turns dbx9p's events into
// those loads. Everything here runs in the loop, one thing at a time.

export default (app) => {
	const D = app.root + "/mnt/discobox";
	const dirs = (p) => app.ls(p).filter((n) => app.isDir(`${p}/${n}`));

	function loadServer(s) {
		const rows = [];
		for (const p of dirs(`${D}/servers/${s}/projects`)) {
			const pd = `${D}/servers/${s}/projects/${p}`;
			if (app.read(`${pd}/default`) !== "true") continue;
			// id name title displayState programState parentSandboxId createdAt
			for (const l of (app.read(`${pd}/index`) || "").split("\n")) {
				if (!l) continue;
				const f = l.split("\t");
				rows.push({ server: s, project: p, id: f[0], name: f[1], title: f[2], display: f[3], program: f[4], parent: f[5], created: f[6] });
			}
		}
		app.data.rows = { ...(app.data.rows || {}), [s]: rows };
	}

	function loadAll() {
		const servers = dirs(`${D}/servers`);
		app.data.servers = servers;
		const rows = {};
		for (const s of servers) rows[s] = (app.data.rows || {})[s] || [];
		app.data.rows = rows;
		for (const s of servers) loadServer(s);
	}

	// The selected sandbox's directory, if it's still there.
	function sandboxDir(sel) {
		if (!sel) return null;
		for (const p of dirs(`${D}/servers/${sel.server}/projects`)) {
			const d = `${D}/servers/${sel.server}/projects/${p}/sandboxes/${sel.id}`;
			if (app.isDir(d)) return d;
		}
		return null;
	}

	function loadSel() {
		const sel = app.state.selected;
		const d = sandboxDir(sel);
		if (!d) { app.data.sel = sel ? { gone: true } : null; return; }
		const tags = {};
		for (const l of (app.read(`${d}/live/tags`) || "").split("\n")) {
			const i = l.indexOf("=");
			if (i > 0) tags[l.slice(0, i)] = l.slice(i + 1);
		}
		let term = null;
		for (const e of dirs(`${d}/execs`))
			if (app.read(`${d}/execs/${e}/primary`) === "true")
				term = { path: `${d}/execs/${e}`, status: app.read(`${d}/execs/${e}/status`) };
		app.data.sel = { display: app.read(`${d}/live/displayState`), tags, term };
	}

	// sel(p): whether a dbx9p path is the selected sandbox or under it.
	const sel = (p) => {
		const s = app.state.selected;
		return s && new RegExp(`^servers/${s.server}/projects/[^/]+/sandboxes/${s.id}(/|$)`).test(p);
	};
	const server = (p) => p.split("/")[1];
	const fields = (ev) => ev.slice(2).map((w) => w.split("=")[0]);

	// One dbx9p event line: `NAME PATH attr=value …`. A burst of them
	// loads each server once (app.soon).
	function follow(line) {
		const ev = line.split(" ");
		const [name, p] = ev;
		if (name === "resync" || name === "lost") return app.soon("all", loadAll);
		if (!p) return;
		const f = fields(ev);
		const some = (...xs) => xs.some((x) => f.includes(x));
		const reServer = () => app.soon("server " + server(p), () => loadServer(server(p)));
		const reSel = () => sel(p) && app.soon("sel", loadSel);
		let m;
		if (/^servers\/[^/]+\/projects\/[^/]+\/sandboxes\/[^/]+\/execs\/[^/]+$/.test(p)) {
			if (name === "new" || some("status")) reSel();
		} else if (/\/sandboxes\/[^/]+\/meta$/.test(p)) {
			if (name === "update" && some("name")) { reServer(); reSel(); }
		} else if (/\/sandboxes\/[^/]+\/live(\/program)?$/.test(p)) {
			if (name === "new" || some("displayState", "state", "parentSandboxId")) { reServer(); reSel(); }
			if (some("tags")) reSel();
		} else if ((m = /^servers\/[^/]+\/projects\/[^/]+\/sandboxes\/[^/]+$/.exec(p))) {
			if (name === "new" || name === "delete") { reServer(); reSel(); }
		} else if (/^servers\/[^/]+(\/projects\/[^/]+)?$/.test(p)) {
			if (name === "new" || name === "delete") app.soon("all", loadAll);
		}
	}

	return { D, loadAll, loadServer, loadSel, follow, sandboxDir };
};
