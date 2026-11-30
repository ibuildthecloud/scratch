// term.js: the main pane's terminal is the selected sandbox's primary
// agent terminal, live. A bridge opens dbx9p's execs/EID/attach once,
// read-write: one cat copies what it reads (a screen dump, then live
// output) into the terminal node's out, and another copies the node's
// keys (what's typed, already encoded) into it, which dbx9p sends as
// input. The program is told the pane's size once the attach is open, and
// on every resize.
//
// It's a resource: made again when the terminal it should show changes
// (another sandbox, or its exec starting or stopping) or the node is made
// again, and what it returns stops the old bridge first.
import fs from "node:fs";

// send(ctl, line): a write to a ctl file, opened as it is (no truncate).
function send(ctl, line) {
	const fd = fs.openSync(ctl, "r+");
	try { fs.writeSync(fd, line + "\n"); } finally { fs.closeSync(fd); }
}

const T = "main/split/left/term";

export default (app) => {
	// say(text): an empty terminal with text in it.
	function say(text) {
		try {
			app.verb(T, "reset");
			app.ctl(`set ${T} gridcols=0 gridrows=0`);
			app.verb(T, "write " + app.quote(text));
		} catch (e) { app.log("term:", e.message); }
	}

	// What the pane should show: the terminal to attach, or why there's none.
	function target() {
		const sel = app.state.selected, s = app.data.sel;
		if (!sel) return { msg: "No sandbox" };
		if (!s) return { msg: "" };
		if (s.gone) return { msg: "The sandbox is gone." };
		if (s.display !== "running") return { msg: `The sandbox is ${s.display || "unknown"}.` };
		if (!s.term) return { msg: "No agent terminal yet." };
		if (s.term.status !== "running") return { msg: `The agent terminal is ${s.term.status}.` };
		return { exec: s.term.path };
	}

	// The bridge follows the target alone (data.termTarget), not every
	// change to the sandbox's details.
	app.derive("termTarget", target);
	// A resource: the bridge lives while the target stays the same, across
	// reloads of this code, and is made again if the terminal node is (a
	// view edit that remakes it).
	app.resource("term", () => app.data.termTarget || { msg: "" }, (t) => {
		if (!t.exec) {
			if (t.msg) say(t.msg);
			app.data.bridge = null;
			return;
		}
		say("");
		const fds = [];
		const open = (p, m) => { const fd = fs.openSync(p, m); fds.push(fd); return fd; };
		let out, keys;
		try {
			const attach = open(`${t.exec}/attach`, "r+");
			out = app.spawn("cat", [], { stdio: [attach, open(`${app.win}/${T}/out`, "w"), "ignore"] });
			keys = app.spawn("cat", [], { stdio: [open(`${app.win}/${T}/keys`, "r"), attach, "ignore"] });
		} catch (e) {
			app.log("term: attach:", e.message);
			say("Can't attach: " + e.message);
			return;
		} finally {
			// The cats have their own copies.
			for (const fd of fds) try { fs.closeSync(fd); } catch {}
		}
		// The attach ended (the program exited): stop taking keys too.
		out.on("exit", () => keys.kill());
		app.data.bridge = { exec: t.exec };
		// Tell the program the pane's size, once dbx9p has the attach open
		// (it refuses a resize with none).
		let n = 0;
		const tell = () => {
			const c = app.read(`${app.win}/${T}/cols`), r = app.read(`${app.win}/${T}/rows`);
			try { send(`${t.exec}/ctl`, `resize ${c} ${r}`); }
			catch { if (++n < 20) timer = setTimeout(tell, 250); }
		};
		let timer = setTimeout(tell, 100);
		return () => {
			clearTimeout(timer);
			out.kill();
			keys.kill();
		};
	}, { node: T });

	// The pane changed size: tell the program, over the bridge's attach.
	app.on("resize", T, (ev) => {
		const b = app.data.bridge;
		if (!b) return;
		try { send(`${b.exec}/ctl`, `resize ${ev.attrs.cols} ${ev.attrs.rows}`); }
		catch (e) { app.log("term: resize:", e.message); }
	});
};
