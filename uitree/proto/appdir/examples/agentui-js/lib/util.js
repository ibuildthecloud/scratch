// util.js: what the other modules share: time and list words (the
// discobox TUI's, as bin/reqlib.awk had them), notifications, dbx9p's ctl
// files, and the overlays (open, close, and which are open).
import fs from "node:fs";

// epoch(s): an RFC 3339 time as seconds since 1970 (NaN if it isn't one).
// Date.parse takes at most milliseconds, so longer fractions are cut.
function epoch(s) {
	if (!s) return NaN;
	return Date.parse(String(s).replace(/(\.\d{3})\d+/, "$1")) / 1000;
}
const now = () => Date.now() / 1000;
function ago(s) {
	if (!s) return "";
	const n = now() - epoch(s);
	if (n < 60) return "just now";
	if (n < 3600) return Math.floor(n / 60) + "m ago";
	if (n < 86400) return Math.floor(n / 3600) + "h ago";
	return Math.floor(n / 86400) + "d ago";
}
function within(s) {
	const n = epoch(s) - now();
	if (n < 60) return "in a moment";
	if (n < 3600) return "in " + Math.floor(n / 60) + "m";
	if (n < 86400) return "in " + Math.floor(n / 3600) + "h";
	return "in " + Math.floor(n / 86400) + "d";
}
// dur(n): seconds as a lifetime: 7200 is "2 hours", 0 "forever".
function dur(n) {
	n = Number(n) || 0;
	if (n === 0) return "forever";
	const units = [[2592000, "month"], [604800, "week"], [86400, "day"], [3600, "hour"], [60, "minute"]];
	for (const [s, w] of units) if (n % s === 0) { const u = n / s; return `${u} ${w}${u === 1 ? "" : "s"}`; }
	return n + "s";
}
// list(s): a field holding a list, as JSON (["a","b"]) or words, as "a, b".
function list(s) {
	s = String(s || "").trim();
	if (s.startsWith("[")) { try { return JSON.parse(s).join(", "); } catch { /* as words */ } }
	return s.split(/\s+/).filter(Boolean).join(", ");
}

export default (app) => {
	const D = app.root + "/mnt/discobox";
	const P9 = (p) => app.root + p; // a Plan 9 path in this process's view
	const dirs = (p) => app.ls(p).filter((n) => app.isDir(`${p}/${n}`));
	// field(p): a dbx9p field file, its lines joined by spaces ("" if none).
	const field = (p) => (app.read(p) || "").split("\n").filter((l) => l !== "").join(" ");

	// notify(type, text): a notification in the window. secret: a value
	// being sent, which a server's message might quote: then it isn't shown.
	function notify(type, text, secret) {
		if (secret && String(text).includes(secret)) text = "The server refused it (its message quoted the value, so it is not shown here)";
		app.ctl(`notify ${app.quote(String(text))} type=${type}`);
	}

	// dbxctl(ctl, line): one line to a dbx9p ctl file: "" if it took it,
	// else why not. dbx9p answers on the same open: what a read gives after
	// the write (`error: …` for a refusal), as Node sees only an errno.
	// line may hold a secret value: it goes to the file and nowhere else.
	function dbxctl(ctl, line) {
		let fd;
		try { fd = fs.openSync(ctl, "r+"); } catch (e) { return `can't open ${ctl.replace(app.root, "")}: ${e.code}`; }
		let werr = null, answer = "";
		try { fs.writeSync(fd, line + "\n"); } catch (e) { werr = e; }
		try {
			const b = Buffer.alloc(8192);
			const n = fs.readSync(fd, b, 0, b.length, 0);
			answer = b.toString("utf8", 0, n).trim();
		} catch { /* no answer */ }
		try { fs.closeSync(fd); } catch {}
		if (/^error: /.test(answer)) return answer.slice(7);
		if (werr) return answer || werr.code || String(werr.message);
		return "";
	}
	// send(ctl, line): one write to a ctl file, opened as it is (a plain
	// write would also truncate, which a 9P server may refuse). Throws.
	function send(ctl, line) {
		const fd = fs.openSync(ctl, "r+");
		try { fs.writeSync(fd, line + "\n"); } finally { fs.closeSync(fd); }
	}
	// poke(ctl, verb): a send whose failure doesn't matter (refresh).
	const poke = (ctl, verb) => { try { send(ctl, verb); } catch {} };

	// defproj(srv): the server's default project's directory, if it has one.
	function defproj(srv) {
		for (const p of dirs(`${D}/servers/${srv}/projects`))
			if (app.read(`${D}/servers/${srv}/projects/${p}/default`) === "true") return `${D}/servers/${srv}/projects/${p}`;
		return null;
	}

	// Overlays (the runtime keeps which are open). The web page, a native
	// view drawn over everything GPUI draws, gives up its height while one
	// of these is (bin/webpane in agentui).
	const COVER = ["requests", "answer", "secrets", "newsecret", "rotate", "bindings", "confirm", "settings", "upload", "ports"];
	const open = (name) => app.open(name), close = (name) => app.close(name), isOpen = (name) => app.isOpen(name);
	app.bind("main/split/right/page", () => ({ style: COVER.some(isOpen) ? "flex-none h=0 min-h=0" : null }));

	// value(path): a node's value file's first line (a form field, a
	// table's pick).
	const value = (p) => (app.read(`${app.win}/${p}/value`) || "").split("\n")[0];
	const setValue = (p, v) => app.ctl(`set ${p} value=${app.quote(v)}`);

	return { D, P9, dirs, field, notify, dbxctl, send, poke, defproj, open, close, isOpen, value, setValue, epoch, ago, within, dur, list, now };
};
export const time = { epoch, ago, within, dur, list };
