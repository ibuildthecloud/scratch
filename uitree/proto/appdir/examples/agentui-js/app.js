// agentui, on the JavaScript runtime (../../js): discobox's sandboxes from
// dbx9p, live. The sidebar lists every server's sandboxes; the picked one's
// agent terminal fills the left pane, its issue, PR, desktop or a port in
// the web pane, its sources in the file tree; and what waits on you
// (credential, trust, refresh, adoption and API access requests) is
// answered from the requests sheet, with the secrets to answer them with
// managed in the secrets dialog.
//
// Where things are:
//	view/		the design: view/main.ui, view/overlays.ui, view/window
//	state/		view state: selected, view, collapsed, webmode, panes,
//			settings, secretsServer, ui (panel sizes)
//	app.data	what dbx9p says (lib/dbx.js), and what's on screen now
//			(open overlays, the file tree, the dialogs' contents)
//	lib/		one module per part, each saying which of agentui's
//			scripts it is
import utilOf from "./lib/util.js";
import dbxOf from "./lib/dbx.js";
import filesOf from "./lib/files.js";
import barOf from "./lib/bar.js";
import sidebar from "./lib/sidebar.js";
import term from "./lib/term.js";
import requestsOf from "./lib/requests.js";
import secretsOf from "./lib/secrets.js";
import profile from "./lib/profile.js";
import debug from "./lib/debug.js";

export default (app) => {
	const u = utilOf(app);
	const dbx = dbxOf(app, u);
	const files = filesOf(app, u);
	// Late-bound: modules that open each other's dialogs.
	const more = {};
	const nav = barOf(app, u, dbx, files);
	sidebar(app, u, dbx, nav);
	term(app);
	const rq = requestsOf(app, u, dbx, more);
	const sec = secretsOf(app, u, dbx, rq);
	more.openSecrets = sec.openSecrets;
	more.reloadSecrets = sec.reload;
	profile(app, u, more);
	debug(app, files);

	// Everything from dbx9p at start (and after a reload of this code),
	// then what its events say changed.
	app.onLoad(() => {
		if (!app.isDir(u.D + "/servers")) return app.log("dbx9p isn't mounted at /mnt/discobox (see mounts)");
		dbx.loadAll();
		// The web pane's page and the file tree, once per run (not on
		// every reload of this code).
		if (!app.data.started) { app.data.started = true; nav.restore(); }
	});
	app.stream(u.D + "/events", dbx.follow);
};
