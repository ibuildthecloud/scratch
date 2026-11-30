// dbx.js: discobox, from dbx9p (mounted at /mnt/discobox: see mounts),
// into app.data. watch and the bin/ scripts that read dbx9p in agentui.
//
//	data.servers	the servers' names
//	data.rows	{ SERVER: [row] }: each server's default project's
//			sandboxes, from its index
//	data.sel	the selected sandbox: { dir, display, tags, term, ports }
//	data.requests	what waits on you, every default project's inbox,
//			newest first (bin/requests)
//
// follow() turns dbx9p's events into loads; a burst loads each thing once.

// The fields a request's kind may have (bin/requests); the rest are
// empty files.
const REQ_FIELDS = ["id", "sandboxId", "requesterSandboxId", "createdAt", "name", "envName", "justification", "secretId", "secretName", "cause", "host", "childName", "childSandboxId", "requesterName", "readOnly", "ttlSeconds", "grantTTLSeconds"];

export default (app, u) => {
	const { D, dirs, field } = u;

	function loadServer(s) {
		const rows = [];
		const p = u.defproj(s);
		if (p) {
			// id name title displayState programState parentSandboxId createdAt
			for (const l of (app.read(`${p}/index`) || "").split("\n")) {
				if (!l) continue;
				const f = l.split("\t");
				rows.push({ server: s, project: p.split("/").pop(), id: f[0], name: f[1], title: f[2], display: f[3], program: f[4], parent: f[5], created: f[6] });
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
		loadRequests();
		loadSel();
	}

	// A sandbox's title, from the index: its title, else its name.
	function title(srv, id) {
		if (!id) return "";
		const r = ((app.data.rows || {})[srv] || []).find((x) => x.id === id);
		return r ? r.title || r.name : id;
	}

	function sandboxDir(sel) {
		if (!sel) return null;
		for (const p of dirs(`${D}/servers/${sel.server}/projects`)) {
			const d = `${D}/servers/${sel.server}/projects/${p}/sandboxes/${sel.id}`;
			if (app.isDir(d)) return d;
		}
		return null;
	}

	// The selected sandbox: its state, tags (issue, pr, repo), its primary
	// terminal and its ports (each forwarded one has local and url).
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
		const ports = dirs(`${d}/ports`).map((k) => {
			const f = (n) => field(`${d}/ports/${k}/${n}`);
			return { key: k, port: f("port"), local: f("local"), protocol: f("protocol"), serviceId: f("serviceId"), serviceName: f("serviceName"), url: f("url") };
		});
		app.data.sel = { dir: d, display: app.read(`${d}/live/displayState`), tags, term, ports };
	}

	// Every default project's inbox (approval-requests/, pending only).
	function loadRequests() {
		const out = [];
		for (const s of app.data.servers || []) {
			const p = u.defproj(s);
			if (!p) continue;
			for (const key of dirs(`${p}/approval-requests`)) {
				const e = `${p}/approval-requests/${key}`;
				const kind = field(`${e}/kind`);
				const o = `${e}/${kind}`;
				const v = {};
				const have = new Set(app.ls(o));
				for (const f of REQ_FIELDS) if (have.has(f)) v[f] = field(`${o}/${f}`);
				const json = app.read(`${e}/json`) || "";
				const parts = [];
				if (json.includes('"use":{')) parts.push("use");
				if (json.includes('"delegate":{')) parts.push("delegate");
				const routes = {};
				for (const part of ["use", "delegate"])
					routes[part] = dirs(`${o}/${part}/routes`).sort((a, b) => a - b)
						.map((n) => ({ hosts: field(`${o}/${part}/routes/${n}/hosts`), paths: field(`${o}/${part}/routes/${n}/paths`), methods: field(`${o}/${part}/routes/${n}/methods`) }));
				out.push({ server: s, dir: p, project: p.split("/").pop(), key, kind, v, parts, routes, add: field(`${o}/use/add`) });
			}
		}
		out.sort((a, b) => (u.epoch(b.v.createdAt) || 0) - (u.epoch(a.v.createdAt) || 0));
		app.data.requests = out;
	}

	// where(req, part): a part's routes, each "METHODS HOSTS PATHS", by "; ".
	function where(req, part) {
		return (req.routes[part] || []).map((r) => {
			let w = u.list(r.hosts);
			if (r.paths) w += " " + u.list(r.paths);
			if (r.methods) w = u.list(r.methods) + " " + w;
			return w;
		}).join("; ");
	}

	// Forwarding: the selected sandbox's ports while it runs, and not the
	// one before (bin/ports forward). data.fwd is the ports directory.
	function forward() {
		const s = app.data.sel;
		const want = s && s.dir && s.display === "running" ? `${s.dir}/ports` : null;
		const old = app.data.fwd || null;
		if (old && old !== want) u.poke(`${old}/ctl`, "unforward");
		if (want) u.poke(`${want}/ctl`, "forward");
		app.data.fwd = want;
	}

	// sel(p): whether a dbx9p path is the selected sandbox or under it.
	const sel = (p) => {
		const s = app.state.selected;
		return !!s && new RegExp(`^servers/${s.server}/projects/[^/]+/sandboxes/${s.id}(/|$)`).test(p);
	};

	// One dbx9p event line: `NAME PATH attr=value …`.
	function follow(line) {
		const ev = line.split(" ");
		const [name, p] = ev;
		if (name === "resync" || name === "lost") return app.soon("all", loadAll);
		if (!p) return;
		const f = ev.slice(2).map((w) => w.split("=")[0]);
		const some = (...xs) => xs.some((x) => f.includes(x));
		const srv = p.split("/")[1];
		const reServer = () => app.soon("server " + srv, () => loadServer(srv));
		const reSel = () => sel(p) && app.soon("sel", loadSel);
		const SB = "^servers/[^/]+/projects/[^/]+/sandboxes/[^/]+";
		const is = (re) => new RegExp(re).test(p);
		if (is(`${SB}/execs/[^/]+/`)) return;
		if (is(`${SB}/execs/[^/]+$`)) { if (name === "new" || some("status")) reSel(); return; }
		if (is(`${SB}/meta$`)) { if (name === "update" && some("name")) { reServer(); reSel(); } return; }
		if (is(`${SB}/live(/program)?$`)) {
			if (name === "new" || some("displayState", "state", "parentSandboxId")) {
				reServer();
				if (sel(p)) app.soon("sel", () => { loadSel(); if (some("displayState")) forward(); });
			}
			if (some("tags")) reSel();
			return;
		}
		if (is(`${SB}/ports(/[^/]+)?$`)) {
			if (name === "new" || name === "delete" || some("local", "url", "serviceName", "protocol")) reSel();
			return;
		}
		if (is(`${SB}/`)) return;
		if (is(`${SB}$`)) { if (name === "new" || name === "delete") { reServer(); reSel(); } return; }
		if (is("^servers/[^/]+/projects/[^/]+/approval-requests/[^/]+/")) return;
		if (is("^servers/[^/]+/projects/[^/]+/approval-requests/[^/]+$")) {
			if (name === "new" || name === "delete" || some("kind")) app.soon("requests", loadRequests);
			return;
		}
		if (is("^servers/[^/]+/projects/[^/]+/(secrets|secret-bindings)/[^/]+/")) return;
		if (is("^servers/[^/]+/projects/[^/]+/(secrets|secret-bindings)/[^/]+$")) {
			app.data.secretsDirty = (app.data.secretsDirty || 0) + 1;
			return;
		}
		if (is("^servers/[^/]+/projects/[^/]+/")) return;
		if (is("^servers/[^/]+(/projects/[^/]+)?$")) { if (name === "new" || name === "delete") app.soon("all", loadAll); }
	}

	return { loadAll, loadServer, loadSel, loadRequests, sandboxDir, title, where, forward, follow };
};
