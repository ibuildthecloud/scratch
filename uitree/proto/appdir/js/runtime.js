// runtime.js: the appdir runtime for apps written in JavaScript. One Node
// process in h9 (a Linux program from #L) runs the whole app: it reads
// every stream the app follows in one loop, runs the app's handlers there
// one at a time, and keeps the window equal to what the app's view says.
//
// The app directory:
//	view/main.ui	the view definition: the main window's tree, as a
//			uitree document. Yours: edit it, and the window follows
//	view/overlays.ui	its popovers, dialogs and sheets, the same way
//	view/window	ctl lines for the window (title, size)
//	ui/...		files written to the same path under $ui (theme, assets)
//	state/KEY	view state: one file per key (JSON, or a plain string).
//			The app's to write; kept across runs, and an edit to a
//			file reaches the app as a change
//	app.js		the app, an ES module: export default (app) => { … },
//			and the modules it imports. Reloaded when any of them
//			changes
//	package.json	{ "type": "module" }: .js files are ES modules
//	mounts		other 9P servers to mount (appdir reads it)
//
// Data (app.data) is only in memory: it comes from the app's streams and
// reads, and .appdir/data.json shows it. The window itself is output: what
// the view definition says, with the app's bind and children functions
// laid over it. Nothing the app or a user does to the window is saved
// into view/ unless you ask (`dev DIR save`).
import fs from "node:fs";
import path from "node:path";
import cp from "node:child_process";
import { createRequire, registerHooks } from "node:module";
import { pathToFileURL } from "node:url";
import * as doc from "./doc.js";
import * as model from "./model.js";

const ui = process.env.ui || "/mnt/ui";
const W = "win/main";
const win = `${ui}/${W}`;
const dir = process.cwd();
const LOG = path.join(dir, ".appdir.log");
fs.mkdirSync(path.join(dir, ".appdir"), { recursive: true });
fs.writeFileSync(LOG, "");

function log(...a) {
	const s = a.map((x) => (typeof x === "string" ? x : x instanceof Error ? x.stack || x.message : JSON.stringify(x))).join(" ");
	fs.appendFileSync(LOG, s + "\n");
	process.stderr.write("appjs: " + s + "\n");
}
process.on("uncaughtException", (e) => log("uncaught:", e));
process.on("unhandledRejection", (e) => log("unhandled rejection:", e));

// ---- Files ----

const read = (p) => {
	try {
		const s = fs.readFileSync(p, "utf8");
		return s.endsWith("\n") ? s.slice(0, -1) : s;
	} catch { return null; }
};
// settled(p): the file's text once two polls in a row read the same (an
// editor's save can be read half-written), else undefined. null: no file.
const lastRead = new Map();
function settled(p) {
	const s = read(p);
	const was = lastRead.get(p);
	lastRead.set(p, s);
	return s === was ? s : undefined;
}
const readRaw = (p) => { try { return fs.readFileSync(p); } catch { return null; } };
const ls = (p) => { try { return fs.readdirSync(p); } catch { return []; } };
const isDir = (p) => { try { return fs.statSync(p).isDirectory(); } catch { return false; } };

// lines(p, fn): call fn with each line of a file that streams (events,
// trace), for as long as it does. Each open is its own subscription.
async function lines(p, fn) {
	const fh = await fs.promises.open(p, "r");
	const buf = Buffer.alloc(65536);
	let rest = "";
	try {
		for (;;) {
			const { bytesRead } = await fh.read(buf, 0, buf.length, null);
			if (!bytesRead) break;
			rest += buf.toString("utf8", 0, bytesRead);
			let i;
			while ((i = rest.indexOf("\n")) >= 0) {
				const l = rest.slice(0, i);
				rest = rest.slice(i + 1);
				fn(l);
			}
		}
	} finally { await fh.close().catch(() => {}); }
}

// ---- The window's types, for props that go back to their default ----

const typeCache = new Map();
function types(t) {
	if (typeCache.has(t)) return typeCache.get(t);
	const d = { defaults: new Map(), flags: new Set(), bools: new Set() };
	for (const l of (read(`${ui}/types/${t}/spec`) || "").split("\n")) {
		const w = l.trim().split(/\s+/);
		if (w[0] === "prop") {
			const def = w.find((x) => x.startsWith("default="));
			if (w[2] === "bool") d.bools.add(w[1]);
			d.defaults.set(w[1], def ? def.slice(8) : w[2] === "bool" ? "off" : "");
		} else if (w[0] === "word" && w.includes("kind=flag")) w.slice(1).filter((x) => !x.includes("=")).forEach((x) => d.flags.add(x));
	}
	typeCache.set(t, d);
	return d;
}

// ---- Writing the window ----

// One write per batch: the lines in it apply together (core.md §
// Commands). A batch over 60 KB goes as several, split between commands.
// A refused batch is tried again a line at a time, so the rest applies
// and the bad line is named; the lines refused are returned. (The window
// then isn't what the batch meant: render reads it back.)
function writeCtl(ops) {
	const refused = [];
	if (!ops.length) return refused;
	const chunks = [];
	let cur = [], size = 0;
	for (const o of ops) {
		if (size + o.length > 60000 && cur.length) { chunks.push(cur); cur = []; size = 0; }
		cur.push(o);
		size += o.length + 1;
	}
	chunks.push(cur);
	for (const c of chunks) {
		stats.writes++;
		try { fs.writeFileSync(`${win}/ctl`, c.join("\n") + "\n"); }
		catch (e) {
			for (const o of c) {
				try { fs.writeFileSync(`${win}/ctl`, o + "\n"); }
				catch (e2) { stats.refused++; refused.push(o); log(`refused (${e2.code}): ${o.split("\n")[0]}`); }
			}
		}
	}
	return refused;
}

// ---- The store: state and data, and what depends on them ----

const store = new Map();
const dirty = new Set();
const ver = new Map(); // key -> how many times it has changed
let tracking = null;
const same = (a, b) => a === b || (typeof a === "object" && typeof b === "object" && a !== null && b !== null && JSON.stringify(a) === JSON.stringify(b));

function get(k) {
	if (tracking) tracking.add(k);
	return store.get(k);
}
function set(k, v) {
	if (same(store.get(k), v)) return;
	if (v === undefined) store.delete(k);
	else store.set(k, v);
	ver.set(k, (ver.get(k) || 0) + 1);
	dirty.add(k);
	if (k.startsWith("state.")) stateDirty.add(k.slice(6));
	if (k.startsWith("data.")) dataDirty = true;
	schedule();
}
const ns = (prefix) => new Proxy({}, {
	get: (_, k) => (typeof k === "string" ? get(prefix + k) : undefined),
	set: (_, k, v) => { set(prefix + k, v); return true; },
	deleteProperty: (_, k) => { set(prefix + k, undefined); return true; },
	ownKeys: () => [...store.keys()].filter((k) => k.startsWith(prefix)).map((k) => k.slice(prefix.length)),
	getOwnPropertyDescriptor: (_, k) => (store.has(prefix + k) ? { enumerable: true, configurable: true, value: store.get(prefix + k) } : undefined),
});

// state/KEY on disk: a string is written as is, unless it would read back
// as something else (a number, true); anything else as JSON.
const STATE = path.join(dir, "state");
const stateDirty = new Set();
const stateSeen = new Map(); // KEY -> text last read or written
const encode = (v) => {
	if (typeof v === "string") { try { JSON.parse(v); return JSON.stringify(v) + "\n"; } catch { return v + "\n"; } }
	return JSON.stringify(v, null, "\t") + "\n";
};
const decode = (s) => { const t = s.replace(/\n$/, ""); try { return JSON.parse(t); } catch { return t; } };
function saveState() {
	for (const k of stateDirty) {
		const v = store.get("state." + k), f = path.join(STATE, k);
		try {
			if (v === undefined) { fs.rmSync(f, { force: true }); stateSeen.delete(k); continue; }
			fs.mkdirSync(STATE, { recursive: true });
			const s = encode(v);
			fs.writeFileSync(f, s);
			stateSeen.set(k, s);
		} catch (e) { log(`state/${k}:`, e.message); }
	}
	stateDirty.clear();
}
function pollState() {
	const now = new Set(ls(STATE).filter((k) => !k.startsWith(".")));
	for (const k of now) {
		const s = settled(path.join(STATE, k));
		if (s === null || s === undefined) continue;
		if (stateSeen.get(k) === s + "\n") continue;
		stateSeen.set(k, s + "\n");
		set("state." + k, decode(s));
		stateDirty.delete(k);
	}
	for (const k of [...stateSeen.keys()]) if (!now.has(k)) { stateSeen.delete(k); set("state." + k, undefined); stateDirty.delete(k); }
}

let dataDirty = false, dataTimer = null;
function snapshotData() {
	if (!dataDirty || dataTimer) return;
	dataTimer = setTimeout(() => {
		dataTimer = null;
		dataDirty = false;
		const o = {};
		for (const [k, v] of store) if (k.startsWith("data.")) o[k.slice(5)] = v;
		try { fs.writeFileSync(path.join(dir, ".appdir/data.json"), JSON.stringify(o, null, 1) + "\n"); } catch {}
	}, 1000);
}

// ---- The app: what its module registers ----

// A reaction runs a function, remembers what it read, and runs again when
// any of that changes.
function react(r) {
	const prev = tracking;
	tracking = new Set();
	try { r.result = r.fn(); r.ok = true; }
	catch (e) { log(`${r.kind} ${r.key}:`, e); r.ok = false; }
	finally {
		r.deps = new Map([...tracking].map((k) => [k, ver.get(k) || 0]));
		tracking = prev;
	}
}

let reg = null; // what the current module registered
const fresh = () => ({ handlers: [], binds: new Map(), owns: new Map(), derives: new Map(), effects: new Map(), streams: new Map(), loads: [], keeps: [], timers: [], afters: new Map() });
let effects = new Map(); // key -> { kind, fn, deps, cleanup } (effects and resources)
const streams = new Map(); // file -> { fn } (a reader, once started, runs for good)

function glob(p) {
	const re = p.split("**").map((s) => s.split("*").map((x) => x.replace(/[.+?^${}()|[\]\\]/g, "\\$&")).join("[^/]*")).join(".*");
	return new RegExp("^" + re + "$");
}

// Counts, for `dev DIR eval app.stats`.
const stats = { events: 0, lines: 0, tasks: 0, flushes: 0, writes: 0, refused: 0 };

const api = {
	ui, win, dir, W, stats,
	// root: where the Plan 9 namespace is in this process's view ("/9"
	// for a Linux program in h9), for paths such as a mount's.
	root: ui.startsWith("/9/") ? "/9" : "",
	state: ns("state."),
	data: ns("data."),
	get, set, log, h: model.h,
	read, ls, isDir,
	// write(p, s): a file. Under $ui, the window is brought up to date first.
	write(p, s) { if (p.startsWith(ui + "/")) current(); fs.writeFileSync(p, s); },
	// ctl(lines): lines to the window's ctl now, in one write, after the
	// window is brought up to date (what this handler changed is drawn
	// first). A set here is the app's, not the design's: save leaves it out.
	ctl(l) {
		const lines = Array.isArray(l) ? l : [l];
		current();
		writeCtl(lines);
		direct(lines);
	},
	// verb(path, v): a verb on a node's own ctl (reset, write, back…),
	// after the window is brought up to date.
	verb(p, v) { current(); fs.writeFileSync(`${win}/${p}/ctl`, v + "\n"); },
	// open(name), close(name): an overlay (over/NAME). Sent once the
	// window has been written, so it shows what this handler drew.
	// isOpen(name) is tracked: what reads it runs again when it changes.
	open(name) { overlay(name, true); },
	close(name) { overlay(name, false); },
	isOpen(name) { return !!(get("ui.open") || {})[name]; },
	// reset(path): the node is made again at the next render, from the
	// view (and the app's functions), so what the user did to it goes: a
	// form's fields back to their defaults.
	reset(p) { resets.add(p); schedule(); },
	quote: doc.quote,
	spawn: cp.spawn,
	// on(events, where, fn): run fn(ev) for each event named in events
	// ("click", "click|submit", "*") on a node whose path matches where
	// (a glob: * within a name, ** across names), or whose key does if
	// where starts with # ("#sbx:*"). Every match runs, in the order
	// registered. Events of the main window and app-level ones (no win=)
	// reach a handler, unless opts.win names another window.
	on(names, where, fn, opts = {}) {
		const n = names === "*" ? null : new Set(names.split("|"));
		const byKey = where.startsWith("#");
		const re = glob(byKey ? where.slice(1) : where);
		reg.handlers.push({ n, byKey, re, fn, win: opts.win || "main", where: `${names} ${where}` });
	},
	// bind(path, fn): fn() gives props for the view's node at path.
	// Several bindings of one node merge, the later winning a prop both set.
	bind(p, fn) { reg.binds.set(`${p}#${reg.binds.size}`, { kind: "bind", key: p, path: p, fn }); },
	// children(path, fn): fn() gives the node's children past the view's,
	// made with app.h.
	children(p, fn) { reg.owns.set(p, { kind: "children", key: p, fn }); },
	// effect(key, fn): run fn, after the window is written, when what it
	// reads changes; what it returns is called before the next run. A
	// reload runs it again.
	effect(key, fn) { reg.effects.set(key, { kind: "effect", key, fn }); },
	// resource(key, identity, start, opts): something that lives while
	// identity() stays the same (a terminal attached to an exec): start(id)
	// makes it and returns how to stop it. It survives reloads; it's
	// remade when the identity changes, and with opts.node, when that node
	// of the window is made again.
	resource(key, identity, start, opts = {}) {
		reg.effects.set(key, { kind: "resource", key, identity, start, node: opts.node });
	},
	// derive(key, fn): data.KEY is fn(), kept current. Whatever reads it
	// runs again only when its value changes, not whenever what fn reads
	// does. Derived values are worked out before the window is.
	derive(key, fn) { reg.derives.set(key, { kind: "derive", key, fn: () => { set("data." + key, fn()); } }); },
	// stream(file, fn): fn(line) for each line of a file that streams,
	// run in the loop like a handler.
	stream(file, fn) { reg.streams.set(file, fn); },
	// onLoad(fn): run at start and after every reload.
	onLoad(fn) { reg.loads.push(fn); },
	// defaults({key: value}): state a fresh app starts with.
	defaults(o) { for (const [k, v] of Object.entries(o)) if (!store.has("state." + k)) set("state." + k, v); },
	// keep(path, prop): a prop the user changes in the window (a panel's
	// size) kept in state/ui and put back at start.
	keep(p, prop) { reg.keeps.push([p, prop]); },
	// soon(key, fn): run fn in the loop once, however many times this is
	// called before it runs (a burst of events, one reload of the data).
	soon(key, fn) {
		if (queue.some((q) => q.soon === key)) return;
		enqueue({ soon: key, what: "soon " + key, run: () => fn(api) });
	},
	// after(ms, key, fn): run fn in the loop in ms, once however often
	// this is called before then (a redraw at most every ms).
	after(ms, key, fn) {
		if (reg.afters.has(key)) return;
		reg.afters.set(key, setTimeout(() => { reg.afters.delete(key); api.soon(key, fn); }, ms));
	},
	every(ms, fn) { reg.timers.push(setInterval(() => enqueue({ run: fn, what: "every" }), ms)); },
};

// ---- The loop ----

const queue = [];
const STATE_EVENTS = new Set(["change", "select", "resize", "move", "scroll", "hover", "focus", "blur"]);
function enqueue(t) {
	// A state event replaces a queued one about the same node.
	if (t.ev && STATE_EVENTS.has(t.ev.name)) {
		const i = queue.findIndex((q) => q.ev && q.ev.name === t.ev.name && q.ev.path === t.ev.path && q.ev.win === t.ev.win);
		if (i >= 0) queue.splice(i, 1);
	}
	queue.push(t);
	schedule();
}
let running = false, scheduled = false;
function schedule() {
	if (running || scheduled) return;
	scheduled = true;
	setImmediate(loop);
}
async function loop() {
	scheduled = false;
	running = true;
	try {
		while (queue.length) {
			const t = queue.shift();
			const slow = setTimeout(() => log(`slow: ${t.what} has run for 2s`), 2000);
			stats.tasks++;
			try { await t.run(); }
			catch (e) { log(`${t.what}:`, e); }
			finally { clearTimeout(slow); }
		}
		flush();
	} finally {
		running = false;
		if (queue.length) schedule();
	}
}

// seen(ev): what an event says about the window, before handlers see it.
// An overlay opening or closing (a close by the user is a request the
// host holds until it's answered: answered here), and a node the user
// changed (patch).
const PATCH_EVENTS = new Set(["change", "select", "expand", "collapse", "resize", "toggle"]);
function seen(ev) {
	const m = ev.win === "main" && /^over\/([^/]+)$/.exec(ev.path || "");
	if (m && (ev.name === "open" || ev.name === "close")) {
		if (ev.name === "close" && ev.attrs.seq) { try { fs.writeFileSync(`${win}/${ev.path}/ctl`, `close seq=${ev.attrs.seq}\n`); } catch {} }
		const o = { ...(get("ui.open") || {}) };
		if (ev.name === "open") o[m[1]] = true; else delete o[m[1]];
		set("ui.open", o);
	}
	if (PATCH_EVENTS.has(ev.name)) patch(ev);
}

function dispatch(ev) {
	if (!reg) return;
	const hs = reg.handlers.filter((h) => (!h.n || h.n.has(ev.name)) && h.re.test(h.byKey ? ev.key : ev.path)
		&& (ev.win === undefined ? h.win === "main" : ev.win === h.win));
	if (!hs.length) return;
	enqueue({ ev, what: ev.line, run: async () => { for (const h of hs) await h.fn(ev, api); } });
}

// ---- The view: definition, wanted, and what the window has ----

const VIEW = path.join(dir, "view");
let def = { root: { type: "div", name: "root", words: [], props: new Map(), style: [], children: [] }, over: [] };
let have = null; // the model the window has, as far as we know
let want = null;
let viewText = { main: null, over: null, window: null };

function loadView() {
	const m = settled(path.join(VIEW, "main.ui")), o0 = settled(path.join(VIEW, "overlays.ui")), w0 = settled(path.join(VIEW, "window"));
	if (m === undefined || o0 === undefined || w0 === undefined) return false;
	const o = o0 ?? "", w = w0 ?? "";
	let changed = false;
	if (m !== viewText.main || o !== viewText.over) {
		try {
			const roots = m === null ? [] : doc.parse(m + "\n");
			if (roots.length !== 1) throw new Error(`main.ui: want one root, got ${roots.length}`);
			def = { root: roots[0], over: o ? doc.parse(o + "\n") : [] };
			changed = true;
			if (viewText.main !== null) log("view reloaded");
		} catch (e) { log("view:", e.message, "(kept the last one)"); }
		viewText.main = m;
		viewText.over = o;
	}
	if (w !== viewText.window) {
		viewText.window = w;
		const l = w.split("\n").filter((x) => !/^\s*(#|$)/.test(x));
		writeCtl(l);
	}
	return changed;
}

// The ui/ directory, written to $ui as is.
const uiSeen = new Map();
function loadUi() {
	const walk = (rel) => {
		for (const n of ls(path.join(dir, "ui", rel))) {
			const r = rel ? rel + "/" + n : n, f = path.join(dir, "ui", r);
			if (isDir(f)) { walk(r); continue; }
			const b = readRaw(f);
			if (!b || (uiSeen.has(r) && uiSeen.get(r).equals(b))) continue;
			uiSeen.set(r, b);
			try { fs.writeFileSync(`${ui}/${r}`, b); } catch (e) { log(`ui/${r}:`, e.code); }
		}
	};
	walk("");
}

let force = false; // run every reaction (after a reload)
let bound = new Map(); // path -> { props: Set, style } a binding set
let inFlush = false;
const resets = new Set(); // paths to make again at the next render
const verbs = []; // [path, verb]: overlay verbs, sent after the next render
const imperative = new Map(); // path -> { props: Set }: set by app.ctl
const refusedOps = new Set(); // lines the host refused: not sent again as they are

// flush: what changed, worked out and drawn, in this order:
//	derived values, then bindings and children, then the window is
//	written (and the overlay verbs sent), then effects and resources.
// An effect that changes state goes round again.
function flush(noEffects) {
	if (!reg || inFlush) return;
	inFlush = true;
	try {
		for (let round = 0; round < 10; round++) {
			dirty.clear();
			// Stale: something it read has changed since it ran.
			const changed = (r) => !r.deps || [...r.deps].some(([k, n]) => (ver.get(k) || 0) !== n);
			const stale = (r) => force || changed(r);
			for (const r of reg.derives.values()) if (stale(r)) react(r);
			for (const r of [...reg.binds.values(), ...reg.owns.values()]) if (stale(r)) react(r);
			force = false;
			if (noEffects) { compute(); break; }
			render();
			for (const [k, e] of effects) if (changed(e)) runEffect(k, e);
			if (!dirty.size) break;
			if (round === 9) log("flush: state still changing after 10 rounds (a loop between effects?)");
		}
		stats.flushes++;
		saveState();
		snapshotData();
	} finally { inFlush = false; }
}

// runEffect: an effect runs again; a resource is remade only if its
// identity (or its node's life) changed.
function runEffect(k, e) {
	if (e.kind === "resource") {
		const r = { kind: "resource", key: k, fn: () => [e.identity(), e.node ? get("gen." + e.node) || 0 : 0] };
		react(r);
		e.deps = r.deps;
		if (!r.ok) return;
		const id = JSON.stringify(r.result);
		if (id === e.id) return;
		stop(k, e);
		e.id = id;
		try { const c = e.start(r.result[0]); e.cleanup = typeof c === "function" ? c : null; }
		catch (x) { log(`resource ${k}:`, x); }
		return;
	}
	stop(k, e);
	react(e);
	e.cleanup = typeof e.result === "function" ? e.result : null;
}
function stop(k, e) {
	if (!e.cleanup) return;
	try { e.cleanup(); } catch (x) { log(`${e.kind} ${k} cleanup:`, x); }
	e.cleanup = null;
}

// current: the window brought up to date before a direct write, unless
// this is a flush (an effect writing: the window is up to date).
function current() { if (!inFlush) flush(); }

// direct(lines): what app.ctl set, kept in `have` (so the next diff
// starts from the truth) and in `imperative` (so save leaves it out).
function direct(lines) {
	if (!have) return;
	const ix = model.index(have);
	for (const l of lines) {
		const m = /^set (\S+)\s*(.*)$/s.exec(l.split("\n")[0]);
		if (!m) continue;
		let a;
		try { a = doc.parseAttrs(doc.tokenize(m[2])); } catch { continue; }
		const n = ix.get(m[1]);
		const rec = imperative.get(m[1]) || { props: new Set() };
		for (const [k, v] of a.props) { rec.props.add(k); if (n && !a.here.some((h) => h.prop === k)) n.props.set(k, v); }
		imperative.set(m[1], rec);
	}
}

// overlay(name, on): its open state now (for what reads isOpen), and the
// verb once the window is written.
function overlay(name, on) {
	const o = { ...(get("ui.open") || {}) };
	if (on) o[name] = true; else delete o[name];
	set("ui.open", o);
	verbs.push(["over/" + name, on ? "open" : "close"]);
	schedule();
}

// compute: the model the app wants (want), and what bindings own (bound).
function compute() {
	const binds = new Map(), owns = new Map();
	bound = new Map();
	const kept = get("state.ui") || {};
	for (const [p, prop] of reg.keeps) {
		const v = kept[`${p} ${prop}`];
		if (v !== undefined) {
			binds.set(p, { ...(binds.get(p) || {}), [prop]: v });
		}
	}
	for (const r of reg.binds.values()) {
		if (!r.result) continue;
		const b = { ...(binds.get(r.path) || {}) };
		for (const [k, v] of Object.entries(r.result)) {
			// Two style toggles merge; anything else, the later wins.
			if (k === "style" && v && typeof v === "object" && !Array.isArray(v) && b.style && typeof b.style === "object") b.style = { ...b.style, ...v };
			else if (!(k === "style" && v === null)) b[k] = v;
		}
		binds.set(r.path, b);
	}
	for (const [p, r] of reg.owns) if (r.result) owns.set(p, r.result);
	// What each binding owns: its props, and the whole style or just the
	// words it toggles.
	for (const [p, r] of binds) {
		const st = r.style;
		bound.set(p, {
			props: new Set(Object.keys(r).filter((k) => k !== "style")),
			style: st === undefined || st === null ? null : typeof st === "object" && !Array.isArray(st) ? new Set(Object.keys(st)) : "all",
		});
	}
	const warned = new Set();
	want = model.compose(def, binds, owns, (m) => { if (!warned.has(m)) { warned.add(m); warn(m); } });
}

// render: the window made what the app wants, from what it has. A prop
// the user changes (model.USER) is written only if a binding controls it.
// A reset node is deleted and made again. What the host refuses isn't
// sent again as it is; after a refusal the window is read back, so `have`
// is what it is.
function render() {
	compute();
	if (!have) return;
	let base = have;
	const pre = [];
	for (const p of resets) {
		if (model.index(base).has(p)) { base = model.without(base, p); pre.push(`delete ${p}`); }
	}
	resets.clear();
	const controlled = (p, k) => { const b = bound.get(p); return !!b && b.props.has(k); };
	const ops = [...pre, ...model.diff(base, want, types, controlled)];
	const send = ops.filter((o) => !o.startsWith("#") && !refusedOps.has(o));
	ops.filter((o) => o.startsWith("#")).forEach((o) => log(o.slice(2)));
	const refused = writeCtl(send);
	have = model.cloneModel(want);
	if (refused.length) {
		refused.forEach((o) => refusedOps.add(o));
		if (refusedOps.size > 500) refusedOps.clear();
		have = live();
	}
	// A node made (again): what lives on it (a resource) starts over.
	for (const o of send) {
		const m = /^new \S+ (\S+)/.exec(o);
		if (m && !refused.includes(o)) set("gen." + m[1], (get("gen." + m[1]) || 0) + 1);
	}
	// Overlay verbs, now that the window shows what they open.
	for (const [p, v] of verbs.splice(0)) {
		try { fs.writeFileSync(`${win}/${p}/ctl`, v + "\n"); } catch (e) { log(`${p}: ${v}:`, e.code); }
	}
}

// patch(ev): an event says the user changed a node (typed, picked,
// opened, dragged): what the window now has goes into `have`, read from
// the node's files. A prop a binding controls is then written back to
// what the binding says, unless a handler changes the state behind it.
function patch(ev) {
	if (!have || (ev.win && ev.win !== "main") || !ev.path || ev.path === "-") return;
	const n = model.index(have).get(ev.path);
	if (!n) return;
	for (const k of model.USER) {
		const v = read(`${win}/${ev.path === "." ? "" : ev.path + "/"}${k}`);
		if (v === null) continue;
		if (v === "") n.props.delete(k); else n.props.set(k, v);
	}
	schedule();
}

const warnedOnce = new Set();
function warn(m) { if (!warnedOnce.has(m)) { warnedOnce.add(m); log(m); } }

// live(): the window as it is now, read back.
function live() {
	const t = read(`${win}/tree`), o = read(`${win}/over/tree`);
	return { root: doc.parse((t || "div root") + "\n")[0], over: o ? doc.parse(o + "\n") : [] };
}

// ---- Loading the app's code ----

const APP = path.join(dir, "app.js");
function codeFiles() {
	const out = [];
	const walk = (d) => {
		for (const n of ls(d)) {
			if (n.startsWith(".") || n === "node_modules" || n === "state" || n === "view" || n === "ui") continue;
			const f = path.join(d, n);
			if (isDir(f)) walk(f);
			else if (n.endsWith(".js")) out.push(f);
		}
	};
	walk(dir);
	return out;
}
const codeSeen = new Map();
function codeChanged() {
	let changed = false;
	const now = codeFiles();
	const texts = now.map(settled);
	if (texts.includes(undefined)) return false; // being written: next time
	now.forEach((f, i) => { if (codeSeen.get(f) !== texts[i]) { codeSeen.set(f, texts[i]); changed = true; } });
	for (const f of [...codeSeen.keys()]) if (!now.includes(f)) { codeSeen.delete(f); changed = true; }
	return changed;
}

// ES modules can't be taken out of Node's cache, so each load imports
// app.js?v=N, and this hook gives every module it imports from the app
// directory the same ?v=N: a reload is a fresh copy of the app's modules.
// (Old copies stay in memory: fine while developing.)
const APP_URL = pathToFileURL(dir + "/").href;
const RUNTIME_URL = pathToFileURL(path.join(dir, ".appdir") + "/").href;
registerHooks({
	resolve(spec, ctx, next) {
		const r = next(spec, ctx);
		const p = ctx.parentURL;
		if (!p || !p.startsWith(APP_URL) || !r.url.startsWith(APP_URL) || r.url.startsWith(RUNTIME_URL)) return r;
		const v = new URL(p).searchParams.get("v");
		if (!v) return r;
		const u = new URL(r.url);
		u.searchParams.set("v", v);
		return { ...r, url: u.href };
	},
});
let loads = 0;

async function loadApp(first) {
	let mod;
	try { mod = await import(`${APP_URL}app.js?v=${++loads}`); }
	catch (e) { log("app.js didn't load (kept the last one):", e); return; }
	const old = reg;
	reg = fresh();
	try {
		if (typeof mod.default !== "function") throw new Error("app.js: want export default (app) => { … }");
		mod.default(api);
	}
	catch (e) {
		// Half of an app is worse than the last one: keep that.
		reg.timers.forEach(clearInterval);
		reg = old;
		if (old) { log("app.js failed (kept the last one):", e); return; }
		log("app.js:", e);
		reg = fresh();
	}
	if (old) { old.timers.forEach(clearInterval); old.afters.forEach(clearTimeout); }
	// Effects run again, with the new code. A resource is kept: it is
	// checked against its (new) identity at the next flush, and remade only
	// if that changed.
	const next = new Map();
	for (const [k, e] of reg.effects) {
		const o = effects.get(k);
		if (o && o.kind === "resource" && e.kind === "resource") {
			Object.assign(o, { identity: e.identity, start: e.start, node: e.node, deps: null });
			next.set(k, o);
		} else next.set(k, e);
	}
	for (const [k, o] of effects) if (next.get(k) !== o) stop(k, o);
	effects = next;
	// Streams: a reader runs for good, so a reload only changes who gets
	// its lines.
	for (const [f, s] of streams) s.fn = reg.streams.get(f) || null;
	for (const [f, fn] of reg.streams) if (!streams.has(f)) startStream(f, fn);
	force = true;
	for (const fn of reg.loads) enqueue({ what: "onLoad", run: () => fn(api) });
	if (!first) log("app reloaded");
	schedule();
}

function startStream(f, fn) {
	const s = { fn };
	streams.set(f, s);
	lines(f, (l) => { stats.lines++; if (s.fn) enqueue({ what: `${f}: ${l.slice(0, 80)}`, run: () => s.fn && s.fn(l, api) }); })
		.then(() => log(`${f}: ended`))
		.catch((e) => log(`${f}:`, e.message));
}

// ---- Keeping what the user changed (app.keep) ----

function pollKeeps() {
	if (!reg || !reg.keeps.length) return;
	const k = { ...(get("state.ui") || {}) };
	let ch = false;
	for (const [p, prop] of reg.keeps) {
		const v = read(`${win}/${p}/${prop}`);
		if (v !== null && v !== "" && k[`${p} ${prop}`] !== v) { k[`${p} ${prop}`] = v; ch = true; }
	}
	if (ch) {
		// What the window has already: don't write it back.
		set("state.ui", k);
		if (have) {
			const ix = model.index(have);
			for (const [p, prop] of reg.keeps) { const n = ix.get(p); if (n) n.props.set(prop, k[`${p} ${prop}`]); }
		}
	}
}

// ---- Developing: .appdir/ctl ----

const CTL = path.join(dir, ".appdir/ctl"), OUT = path.join(dir, ".appdir/out");
async function devCommand(c) {
	const [verb, ...rest] = c.trim().split(" ");
	const arg = rest.join(" ");
	switch (verb) {
	case "save": {
		const l = model.strip(live(), def, want, bound, imperative);
		fs.writeFileSync(path.join(VIEW, "main.ui"), doc.serialize(l.root));
		fs.writeFileSync(path.join(VIEW, "overlays.ui"), l.over.map((o) => doc.serialize(o)).join(""));
		loadView();
		return "saved view/main.ui and view/overlays.ui";
	}
	case "reset":
		refusedOps.clear();
		have = live();
		force = true;
		schedule();
		return "the window is the view again";
	case "reload":
		codeSeen.clear();
		codeChanged();
		await loadApp(false);
		return "reloaded";
	case "model":
		return doc.serialize(want.root) + want.over.map((o) => doc.serialize(o)).join("");
	case "eval": {
		let f;
		// require, for Node's own modules (fs) in a one-liner.
		const require = createRequire(APP_URL);
		try { f = new Function("app", "h", "require", `return (${arg})`); }
		catch { f = new Function("app", "h", "require", arg); }
		const r = await f(api, model.h, require);
		return r === undefined ? "" : typeof r === "string" ? r : JSON.stringify(r, null, 1);
	}
	default:
		return "commands: save, reset, reload, model, eval JS";
	}
}
function pollCtl() {
	const c = read(CTL);
	if (c === null) return;
	fs.rmSync(CTL, { force: true });
	enqueue({ what: "dev " + c, run: async () => {
		let out;
		try { out = await devCommand(c); } catch (e) { out = "error: " + (e.stack || e.message); }
		fs.writeFileSync(OUT + ".tmp", out + "\n");
		fs.renameSync(OUT + ".tmp", OUT);
	} });
}

// ---- Start ----

// One runtime per app directory: a newer one takes over, and this one
// stops when it sees that.
const RUN = path.join(dir, ".appdir/run");
const runId = `${Date.now()}-${Math.random().toString(36).slice(2)}`;

async function start() {
	fs.writeFileSync(RUN, runId + "\n");
	log("starting in", dir);
	// Every error the host reports, with its text (a refused write's
	// errno, ENOENT and the like, loses it).
	lines(`${ui}/trace`, (l) => { if (l.startsWith("error ")) log("uitree:", l); }).catch(() => {});
	lines(`${ui}/events`, (l) => {
		stats.events++;
		const ev = doc.parseEvent(l);
		if (ev.name === "resync") return;
		// Events were dropped: what the window has is read again.
		if (ev.name === "lost") { log("events lost: reading the window again"); if (have) have = live(); schedule(); return; }
		if (ev.name === "gone" && ev.path === "-") { log("app gone"); process.exit(0); }
		if (ev.name === "close" && ev.win === "main" && ev.path === ".") { log("window closed"); process.exit(0); }
		seen(ev);
		// The window's echo of our own write: not news to the app.
		if (ev.attrs.via === "ctl" && (ev.name === "change" || ev.name === "select")) return;
		dispatch(ev);
	}).then(() => { log("events ended"); process.exit(0); }).catch((e) => { log("events:", e.message); process.exit(1); });

	// Twice: a file counts once two reads agree (settled).
	loadView(); loadView();
	loadUi();
	pollState(); pollState();
	stateDirty.clear();
	dirty.clear();
	codeChanged(); codeChanged();
	reg = fresh();
	if (fs.existsSync(APP)) await loadApp(true);
	else log("no app.js: the view alone");
	// The first render is a document: the window's tree in one write, then
	// what that left out, by diff from what the window then has.
	flush(true);
	try { fs.writeFileSync(`${win}/tree`, doc.serialize(want.root)); } catch (e) { log("tree:", e.message); }
	have = { root: live().root, over: [] };
	if (have.root.children.length === 0 && want.root.children.length) log("the view didn't load: see the uitree: lines above");
	force = true;
	schedule();

	setInterval(() => {
		if (read(RUN) !== runId) { log("another runtime took over this directory: stopping"); process.exit(0); }
		if (loadView()) schedule();
		loadUi();
		pollState();
		// In the loop, so a reload doesn't land in the middle of a handler.
		if (codeChanged()) api.soon("reload app", () => loadApp(false));
		pollCtl();
	}, 250);
	setInterval(pollKeeps, 1000);
	log("ready");
}
await start();
