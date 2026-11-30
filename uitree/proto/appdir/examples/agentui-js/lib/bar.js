// bar.js: the title bar (the picked sandbox, its issue, PR, desktop,
// ports, files and debug buttons), the web pane they drive, the ports
// popover, and the main split's panes. bin/sandbox, bin/links, bin/ports,
// bin/web, bin/open, bin/pane and their handlers in agentui.
//
// View state: state.webmode (what the web pane shows: none, issue, pr,
// desktop, or port for one picked from the ports popover) and state.panes
// ({ right, files }: the split's shown panels). The page's address is the
// web node's own: set when we navigate, and followed by the url box.

const SPLIT = "main/split";
const PAGE = `${SPLIT}/right/page`;
const URL = `${SPLIT}/right/chrome/url`;

export default (app, u, dbx, files) => {
	app.defaults({ webmode: "none", panes: { right: false, files: false } });
	const panes = () => ({ right: false, files: false, ...(app.state.panes || {}) });
	const sel = () => app.data.sel || {};

	// The picked sandbox's row in the index.
	const row = () => {
		const s = app.state.selected;
		return s && ((app.data.rows || {})[s.server] || []).find((r) => r.id === s.id);
	};
	app.bind("main/bar/title", () => {
		const s = app.state.selected, r = row();
		if (!s) return { text: "" };
		return { text: r ? r.title || r.name : "Sandbox gone" };
	});
	app.bind("main/bar/cwd", () => {
		const s = app.state.selected, r = row();
		if (!s) return { text: "" };
		if (!r) return { text: s.id };
		return { text: `${r.name} · ${s.server} · ${r.display}${r.program ? " " + r.program : ""}`.trim() };
	});

	// Ports: the forwarded ones, by number; the desktop is the one whose
	// serviceId is ai.discobox.desktop, if it speaks http(s).
	const forwarded = () => (sel().ports || []).filter((p) => p.local).sort((a, b) => Number(a.port) - Number(b.port));
	const desktop = () => forwarded().find((p) => p.serviceId === "ai.discobox.desktop" && p.url) || null;
	const github = (kind) => {
		const t = sel().tags || {};
		return t.repo && t[kind] ? `https://github.com/${t.repo}${kind === "pr" ? "/pull/" : "/issues/"}${t[kind]}` : null;
	};
	// The kinds of page this sandbox has.
	const has = () => [github("issue") && "issue", github("pr") && "pr", desktop() && "desktop"].filter(Boolean);

	for (const [k, what] of [["issue", "Issue"], ["pr", "Pull request"]])
		app.bind(`main/bar/${k}`, () => {
			const t = sel().tags || {};
			return github(k)
				? { selected: app.state.webmode === k, tooltip: `${what} ${t.repo}#${t[k]}`, style: { hidden: false, "flex-shrink-0": true } }
				: { selected: false, style: { hidden: true } };
		});
	app.bind("main/bar/desktop", () => {
		const d = desktop();
		return d
			? { selected: app.state.webmode === "desktop", tooltip: d.serviceName || "Desktop", style: { hidden: false, "flex-shrink-0": true } }
			: { selected: false, style: { hidden: true } };
	});
	app.bind("main/bar/ports", () => {
		const m = forwarded().length;
		return m ? { tooltip: `Forwarded ports (${m})`, style: { hidden: false, "flex-shrink-0": true } } : { style: { hidden: true } };
	});
	app.bind("main/bar/files", () => ({ selected: panes().files }));

	// The ports popover's rows: a web one can be clicked.
	app.children("over/ports/list", () => forwarded().map((p) => {
		const icon = p.serviceId === "ai.discobox.desktop" ? "monitor" : p.url ? "globe" : "ethernet-port";
		const what = p.serviceName ? `${p.serviceName} · ${p.protocol}` : p.protocol;
		const row = "h-flex items-center gap=10 px=8 py=6 rounded-md text-sm";
		return app.h("div", "p" + p.key, p.url ? { tag: "port:" + p.key, on: "click", style: row + " cursor-pointer hover:bg=accent" } : { style: row }, [
			app.h("icon", "i", { name: icon, style: "text-color=muted-foreground flex-shrink-0" }),
			app.h("text", "t", { text: `:${p.port} → localhost:${p.local}`, style: "flex-1 whitespace-nowrap" }),
			app.h("text", "s", { text: what, style: "text-xs text-color=muted-foreground whitespace-nowrap" }),
		]);
	}));

	// The split shows its panels in state.panes. A panel put back gets the
	// leftover width unless its size is set again, so it is (effects run
	// once the new order is written).
	app.bind(SPLIT, () => {
		const p = panes();
		return { order: ["left", p.right && "right", p.files && "files"].filter(Boolean).join(" ") };
	});
	app.keep(`${SPLIT}/right`, "size");
	app.keep(`${SPLIT}/files`, "size");
	app.effect("panel sizes", () => {
		const p = panes();
		const lines = [];
		for (const k of ["right", "files"]) {
			if (!p[k]) continue;
			const w = app.read(`${app.win}/${SPLIT}/${k}/size`);
			if (w) lines.push(`set ${SPLIT}/${k} size=${w}`);
		}
		if (lines.length) app.ctl(lines);
	});
	const pane = (k, on) => { app.state.panes = { ...panes(), [k]: on }; };

	// navigate(url): the web pane shows url.
	function navigate(url) {
		pane("right", true);
		app.ctl([`set ${PAGE} url=${app.quote(url)}`, `set ${URL} value=${app.quote(url)}`]);
	}
	// web(kind): the page of that kind for the picked sandbox.
	function web(kind) {
		const url = kind === "desktop" ? (desktop() || {}).url : github(kind);
		if (url) navigate(url);
	}
	// open(kind): a title bar button is a toggle.
	function open(kind) {
		if (app.state.webmode === kind) {
			pane("right", false);
			app.state.webmode = "none";
			return;
		}
		app.state.webmode = kind;
		web(kind);
	}
	for (const k of ["issue", "pr", "desktop"]) app.on("click", `main/bar/${k}`, () => open(k));

	// A redraw: a page this sandbox no longer has goes, and the pane with
	// it. (A port page stays: it was picked by hand.)
	app.effect("web follows", () => {
		if (!app.data.sel) return; // not loaded yet
		const mode = app.state.webmode || "none";
		const ok = [...has(), "port"];
		if (mode !== "none" && !ok.includes(mode)) {
			app.state.webmode = "none";
			app.state.panes = { ...panes(), right: false };
		}
	});

	// A sandbox was picked (same: it was picked again): its details, its
	// ports forwarded before the title bar is drawn (so its desktop button
	// can show), the web pane following to the same kind of page or
	// hiding, and the file tree showing its files if it's open.
	function picked(same) {
		dbx.loadSel();
		dbx.forward();
		dbx.loadSel();
		if (same) return;
		const mode = app.state.webmode || "none";
		if (mode !== "none" && has().includes(mode)) web(mode);
		else if (mode !== "none") { pane("right", false); app.state.webmode = "none"; }
		if (panes().files) files.load();
	}

	// The ports popover: a web port's page in the web pane, as the
	// desktop if it is the desktop.
	app.on("click", "#port:*", (ev) => {
		u.close("ports");
		const p = forwarded().find((x) => x.key === ev.key.slice(5));
		if (!p || !p.url) return;
		app.state.webmode = desktop() && desktop().url === p.url ? "desktop" : "port";
		navigate(p.url);
	});

	// The browser bar: back, forward and reload are the page's own verbs;
	// Enter loads what's typed (no scheme: https); a load shows its address.
	app.on("click", `${SPLIT}/right/chrome/*`, (ev) => {
		const v = ev.path.split("/").pop();
		if (["back", "forward", "reload"].includes(v)) app.verb(PAGE, v);
	});
	app.on("submit", URL, () => {
		let url = u.value(URL).trim().split(/\s+/)[0];
		if (!url) return;
		if (!/:\/\//.test(url) && !url.startsWith("about:")) url = "https://" + url;
		app.ctl([`set ${PAGE} url=${app.quote(url)}`, `set ${URL} value=${app.quote(url)}`]);
	});
	app.on("load", PAGE, (ev) => {
		if (ev.attrs.url) app.ctl(`set ${URL} value=${app.quote(ev.attrs.url)}`);
	});

	// The folder button: the file tree, loaded as it opens.
	app.on("click", "main/bar/files", () => {
		if (panes().files) pane("files", false);
		else { pane("files", true); files.load(); }
	});

	// At start: the page the web pane last showed, if the sandbox still
	// has that kind (a port page's address isn't kept).
	function restore() {
		dbx.forward();
		dbx.loadSel();
		const mode = app.state.webmode || "none";
		if (mode !== "none" && has().includes(mode)) web(mode);
		else if (mode !== "none") { pane("right", false); app.state.webmode = "none"; }
		if (panes().files) files.load();
	}

	return { picked, navigate, restore };
};
