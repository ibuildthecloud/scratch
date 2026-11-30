// disco: discobox's sandboxes, live, from dbx9p. The sidebar lists every
// server's sandboxes (lib/sidebar.js), the title bar shows the one picked,
// and the main pane is its agent terminal (lib/term.js).
//
// Where things are:
//	view/		the design (view/main.ui, view/overlays.ui)
//	state/		view state: selected, view, collapsed
//	app.data	what dbx9p says (lib/dbx.js), in memory
//
// Save any of these files and the running app picks it up.
import dbxOf from "./lib/dbx.js";
import sidebar from "./lib/sidebar.js";
import term from "./lib/term.js";

export default (app) => {
	const dbx = dbxOf(app);
	sidebar(app);
	term(app);

	// Data: everything at start (and after a reload of this code), then
	// what dbx9p's events say changed.
	app.onLoad(() => { dbx.loadAll(); dbx.loadSel(); });
	app.stream(dbx.D + "/events", dbx.follow);

	// A new pick: its details.
	app.effect("sel", () => {
		app.state.selected;
		app.soon("sel", dbx.loadSel);
	});

	// The title bar: the picked sandbox, and its issue and PR.
	const row = () => {
		const s = app.state.selected;
		return s && ((app.data.rows || {})[s.server] || []).find((r) => r.id === s.id);
	};
	app.bind("main/bar/title", () => {
		const r = row();
		return { text: r ? r.title || r.name : app.state.selected ? "Sandbox gone" : "" };
	});
	app.bind("main/bar/cwd", () => {
		const r = row();
		return { text: r ? `${r.name} · ${r.server} · ${r.display}${r.program ? " " + r.program : ""}` : "" };
	});
	for (const k of ["issue", "pr"])
		app.bind(`main/bar/${k}`, () => {
			const t = (app.data.sel || {}).tags || {};
			const what = k === "issue" ? "Issue" : "Pull request";
			return t[k] && t.repo
				? { tooltip: `${what} ${t.repo}#${t[k]}`, style: { hidden: false } }
				: { style: { hidden: true } };
		});

	app.on("click", "#new", () => app.log("new session: not built yet"));
};
