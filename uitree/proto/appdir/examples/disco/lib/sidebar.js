// sidebar.js: the sidebar's groups and items, from data.rows as
// state.view says (filter, sort, group, nest), and the view menu that
// changes state.view.

const STATES = ["needs-you", "working", "running", "done", "starting", "suspended", "stopping", "stopped", "failed", "unknown"];

// A sandbox's state, for grouping and sorting: its place in STATES is its rank.
function state(r) {
	if (r.program === "blocked") return "needs-you";
	if (r.display === "running") return { working: "working", done: "done" }[r.program] || "running";
	if (r.display === "error") return "failed";
	return r.display || "unknown";
}
const ICON = {
	"needs-you": "circle-alert", working: "loader-circle", done: "circle-check", running: "circle-dot",
	suspended: "circle-pause", failed: "circle-x", stopped: "circle-stop",
};
const SHOWN = {
	all: () => true,
	running: (r) => r.display === "running",
	blocked: (r) => r.program === "blocked",
	failed: (r) => r.display === "error",
	active: (r) => r.display && r.display !== "stopped" && r.display !== "error",
};
const SORT = {
	newest: (a, b) => (b.created > a.created ? 1 : -1),
	oldest: (a, b) => (a.created > b.created ? 1 : -1),
	title: (a, b) => a.label.toLowerCase().localeCompare(b.label.toLowerCase()),
	state: (a, b) => STATES.indexOf(a.state) - STATES.indexOf(b.state) || SORT.newest(a, b),
};
const DEFAULT_VIEW = { filter: "active", sort: "newest", group: "server", nest: "on" };

export default (app) => {
	const { h } = app;
	app.defaults({ view: DEFAULT_VIEW });
	const view = () => ({ ...DEFAULT_VIEW, ...(app.state.view || {}) });

	// The sidebar's groups: nav's children past the header and footer.
	app.children("nav", () => {
		const v = view();
		const sel = app.state.selected;
		const servers = app.data.servers || [];
		const all = Object.values(app.data.rows || {}).flat()
			.filter(SHOWN[v.filter] || SHOWN.active)
			.map((r) => ({ ...r, label: r.title || r.name, state: state(r) }))
			.sort(SORT[v.sort] || SORT.newest);
		const group = (r) => (v.group === "state" ? r.state : v.group === "none" ? "sandboxes" : r.server);
		const groups = v.group === "server" ? servers
			: v.group === "none" ? ["sandboxes"]
			: STATES.filter((s) => all.some((r) => r.state === s));
		const byId = new Map(all.map((r) => [r.id, r]));
		const kids = new Map();
		const roots = [];
		for (const r of all) {
			const p = byId.get(r.parent);
			if (v.nest !== "off" && p && p.id !== r.id && group(p) === group(r)) {
				if (!kids.has(p.id)) kids.set(p.id, []);
				kids.get(p.id).push(r);
			} else roots.push(r);
		}
		const item = (r, depth = 0) => depth > 32 ? null : h("sidebar-item", r.id, {
			label: r.label,
			icon: ICON[r.state] || "loader-circle",
			active: !!sel && sel.id === r.id,
			badge: r.state === "needs-you" ? "needs you" : null,
			tag: `sbx:${r.server}:${r.id}`,
		}, (kids.get(r.id) || []).map((k) => item(k, depth + 1)));
		const label = (g) => v.group === "state" ? (g === "needs-you" ? "Needs you" : g[0].toUpperCase() + g.slice(1))
			: v.group === "none" ? "Sandboxes" : g;
		return groups.map((g) => h("sidebar-group", g, { label: label(g) }, roots.filter((r) => group(r) === g).map((r) => item(r))));
	});

	// The footer's counts, over every server.
	app.bind("nav/footer/sum", () => {
		const all = Object.values(app.data.rows || {}).flat();
		const n = all.filter(SHOWN.active).length;
		const r = all.filter((x) => x.display === "running").length;
		const b = all.filter((x) => x.program === "blocked").length;
		return { text: `${n} sandboxes · ${r} running · ${b} waiting` };
	});

	// Picking a sandbox: its tag is sbx:SERVER:ID.
	app.on("click", "#sbx:*", (ev) => {
		const [, server, id] = ev.key.split(":");
		app.state.selected = { server, id };
	});

	// The view menu: its controls show state.view, and a change is the new view.
	app.on("click", "nav/header/view", () => app.open("viewmenu"));
	app.bind("over/viewmenu/cols/show/filter", () => ({ value: view().filter }));
	app.bind("over/viewmenu/cols/sort/sort", () => ({ value: view().sort }));
	app.bind("over/viewmenu/cols/group/group", () => ({ value: view().group }));
	app.bind("over/viewmenu/nest", () => ({ value: view().nest }));
	app.on("change", "over/viewmenu/**", (ev) => {
		const k = ev.path.split("/").pop();
		if (k in DEFAULT_VIEW && ev.value) app.state.view = { ...view(), [k]: ev.value };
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
};
