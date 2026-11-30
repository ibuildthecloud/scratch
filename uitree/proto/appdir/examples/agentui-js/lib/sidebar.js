// sidebar.js: the sidebar's groups and items, from data.rows as
// state.view says (filter, sort, group, nest), marked for the requests
// waiting on you; its footer's counts; the view menu; collapsing; and
// picking a sandbox. bin/sidebar(.awk), bin/summary, bin/viewmenu and
// handlers/nav, handlers/action, handlers/over/viewmenu in agentui.

const STATES = ["needs-you", "working", "running", "done", "starting", "suspended", "stopping", "stopped", "failed", "unknown"];
const rank = (s) => { const i = STATES.indexOf(s); return i < 0 ? STATES.length : i; };
function state(display, program) {
	if (program === "blocked") return "needs-you";
	if (display === "running") return { working: "working", done: "done" }[program] || "running";
	if (display === "error") return "failed";
	return display || "unknown";
}
const ICON = {
	"needs-you": "circle-alert", working: "loader-circle", done: "circle-check", running: "circle-dot",
	suspended: "circle-pause", failed: "circle-x", stopped: "circle-stop",
};
function shown(filter, d, p) {
	if (filter === "all") return true;
	if (filter === "running") return d === "running";
	if (filter === "blocked") return p === "blocked";
	if (filter === "failed") return d === "error";
	return !!d && d !== "stopped" && d !== "error";
}
const DEFAULT_VIEW = { filter: "active", sort: "newest", group: "server", nest: "on" };

export default (app, u, dbx, nav) => {
	const { h } = app;
	app.defaults({ view: DEFAULT_VIEW });
	const view = () => ({ ...DEFAULT_VIEW, ...(app.state.view || {}) });

	// The requests waiting on you, per SERVER/ID of the sandbox asking.
	const asking = () => {
		const n = new Map();
		for (const r of app.data.requests || []) {
			const sb = r.v.sandboxId || r.v.requesterSandboxId;
			if (sb) n.set(`${r.server}/${sb}`, (n.get(`${r.server}/${sb}`) || 0) + 1);
		}
		return n;
	};

	app.children("nav", () => {
		const v = view();
		const sel = app.state.selected;
		const asks = asking();
		const all = [];
		for (const r of Object.values(app.data.rows || {}).flat()) {
			const n = asks.get(`${r.server}/${r.id}`) || 0;
			// A sandbox with a request waiting on you needs you, whatever
			// its program says, and shows whatever its state.
			const program = n ? "blocked" : r.program;
			if (!shown(v.filter, r.display, program) && !(n && v.filter !== "running" && v.filter !== "failed")) continue;
			all.push({ ...r, label: r.title || r.name, state: state(r.display, program), asks: n });
		}
		const before = {
			title: (a, b) => a.label.toLowerCase().localeCompare(b.label.toLowerCase()) || (b.created > a.created ? 1 : -1),
			state: (a, b) => rank(a.state) - rank(b.state) || (b.created > a.created ? 1 : -1),
			oldest: (a, b) => (a.created > b.created ? 1 : -1),
			newest: (a, b) => (b.created > a.created ? 1 : -1),
		};
		all.sort(before[v.sort] || before.newest);
		const group = (r) => (v.group === "state" ? r.state : v.group === "none" ? "sandboxes" : r.server);
		let groups;
		if (v.group === "state") {
			groups = STATES.filter((s) => all.some((r) => r.state === s));
			for (const r of all) if (!groups.includes(r.state)) groups.push(r.state);
		} else groups = v.group === "none" ? ["sandboxes"] : app.data.servers || [];
		const byId = new Map(all.map((r) => [r.id, r]));
		const kids = new Map(), roots = [];
		for (const r of all) {
			const p = byId.get(r.parent);
			if (v.nest !== "off" && p && p.id !== r.id && group(p) === group(r)) {
				if (!kids.has(p.id)) kids.set(p.id, []);
				kids.get(p.id).push(r);
			} else roots.push(r);
		}
		const item = (r, depth = 0) => depth > 32 ? null : h("sidebar-item", r.id, {
			label: r.label,
			icon: r.state === "needs-you" ? "circle-alert" : ICON[r.state] || (r.state === "running" ? "circle-dot" : "loader-circle"),
			active: !!sel && sel.id === r.id && sel.server === r.server,
			badge: r.asks === 1 ? "request" : r.asks > 1 ? `${r.asks} requests` : r.state === "needs-you" ? "needs you" : null,
			tag: `sbx:${r.server}:${r.id}`,
		}, (kids.get(r.id) || []).map((k) => item(k, depth + 1)));
		const label = (g) => v.group === "state" ? (g === "needs-you" ? "Needs you" : g[0].toUpperCase() + g.slice(1))
			: v.group === "none" ? "Sandboxes" : g;
		return groups.map((g) => h("sidebar-group", g, { label: label(g) }, roots.filter((r) => group(r) === g).map((r) => item(r))));
	});

	// The footer's counts: shown, running, and waiting on you (each
	// request, and a blocked sandbox not also asking).
	app.bind("nav/footer/sum", () => {
		const all = Object.values(app.data.rows || {}).flat();
		const asks = asking();
		const n = all.filter((r) => shown("active", r.display, r.program)).length;
		const run = all.filter((r) => r.display === "running").length;
		const w = (app.data.requests || []).length + all.filter((r) => r.program === "blocked" && !asks.has(`${r.server}/${r.id}`)).length;
		return { text: `${n} sandboxes · ${run} running · ${w} waiting` };
	});

	// Picking a sandbox.
	app.on("click", "#sbx:*", (ev) => {
		const [, server, id] = ev.key.split(":");
		const old = app.state.selected;
		app.state.selected = { server, id };
		const same = old && old.server === server && old.id === id;
		nav.picked(same);
	});

	// The view menu: its controls show state.view; a change is the new view.
	app.bind("over/viewmenu/cols/show/filter", () => ({ value: view().filter }));
	app.bind("over/viewmenu/cols/sort/sort", () => ({ value: view().sort }));
	app.bind("over/viewmenu/cols/group/group", () => ({ value: view().group }));
	app.bind("over/viewmenu/nest", () => ({ value: view().nest }));
	app.on("change", "over/viewmenu/**", (ev) => {
		const k = ev.path.split("/").pop();
		if (k in DEFAULT_VIEW && ev.value) app.state.view = { ...view(), [k]: ev.value };
	});
	// The same as menu actions: view-KEY-VALUE, view-nest.
	app.on("action", "#view-*", (ev) => {
		const v = view();
		if (ev.key === "view-nest") v.nest = v.nest === "off" ? "on" : "off";
		else {
			const m = /^view-([a-z]+)-(.+)$/.exec(ev.key);
			if (m && m[1] in DEFAULT_VIEW) v[m[1]] = m[2];
		}
		app.state.view = v;
	});

	// Collapsed, the rail is icon-wide: the header keeps its logo, the
	// footer's button its icon, and the summary hides.
	app.on("collapse", "nav", (ev) => { app.state.collapsed = ev.value === "on"; });
	const c = () => !!app.state.collapsed;
	app.bind("nav/header", () => ({ style: c() ? "h-flex items-center justify-center" : null }));
	app.bind("nav/header/t", () => ({ style: { hidden: c() } }));
	app.bind("nav/header/view", () => ({ style: { hidden: c() } }));
	app.bind("nav/footer", () => ({ style: c() ? "v-flex items-center gap=8 py=4" : null }));
	app.bind("nav/footer/new", () => ({ label: c() ? "" : null }));
	app.bind("nav/footer/sum", () => ({ style: { hidden: c() } }));

	app.on("click", "#new", () => u.notify("info", "New session: not built yet"));
};
