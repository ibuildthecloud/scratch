// model.js: the window the app wants (the view definition, with what its
// bindings and children functions say laid over it) and the ctl lines that
// take the window from one such model to the next.
//
// A model is { root, over: [overlay roots] }, in doc.js's node form. Paths
// are the window's: "." for the root, "a/b" below it, "over/NAME" for an
// overlay.
import { clone, attrs, quote } from "./doc.js";

const join = (p, n) => (p === "." ? n : p + "/" + n);

// index(model): path -> node.
function index(model) {
	const m = new Map();
	const walk = (n, p) => {
		m.set(p, n);
		for (const c of n.children) walk(c, join(p, c.name));
	};
	walk(model.root, ".");
	for (const o of model.over) walk(o, "over/" + o.name);
	return m;
}

// str(v): a JS value as a prop's text. Booleans are on/off.
const str = (v) => (v === true ? "on" : v === false ? "off" : String(v));

// applyProps(node, r): a binding's result laid over a node.
//	{ prop: value }	sets it (null or undefined: back to the definition's)
//	style: "words"	replaces the style
//	style: { w: b }	adds (true) or removes (false) style word w
// A boolean prop the definition wrote as a bare word (active) loses the
// word, so the prop decides.
function applyProps(node, r, def) {
	for (const [k, v] of Object.entries(r)) {
		if (k === "style") {
			if (typeof v === "string") node.style = v.split(/\s+/).filter(Boolean);
			else if (Array.isArray(v)) node.style = [...v];
			else if (v)
				for (const [w, on] of Object.entries(v)) {
					node.style = node.style.filter((x) => x !== w);
					if (on) node.style.push(w);
				}
			continue;
		}
		node.words = node.words.filter((w) => w !== k);
		if (v === null || v === undefined) {
			if (def && def.props.has(k)) node.props.set(k, def.props.get(k));
			else node.props.delete(k);
			if (def && def.words.includes(k)) node.words.push(k);
		} else node.props.set(k, str(v));
	}
}

// h(type, name, props, children): a node for a children function.
// props as for a binding (style included); children an array (falsy
// entries skipped).
function h(type, name, props = {}, children = []) {
	const n = { type, name: String(name), words: [], props: new Map(), style: [], children: [], owned: true };
	applyProps(n, props || {});
	for (const c of children.flat()) if (c) n.children.push(c);
	return n;
}

// compose(def, binds, owns, warn): the model the app wants. binds and
// owns are Maps path -> result of the app's bind and children functions.
function compose(def, binds, owns, warn) {
	const m = { root: clone(def.root), over: def.over.map(clone) };
	const ix = index(m);
	const dix = index(def);
	for (const [p, kids] of owns) {
		const n = ix.get(p);
		if (!n) { warn(`children ${p}: no such node in the view`); continue; }
		const have = new Set(n.children.map((c) => c.name));
		for (const k of kids || []) {
			if (!k) continue;
			if (have.has(k.name)) { warn(`children ${p}: ${k.name} is already in the view`); continue; }
			have.add(k.name);
			const mark = (x) => { x.owned = true; x.children.forEach(mark); };
			mark(k);
			n.children.push(k);
			const walk = (x, q) => { ix.set(q, x); x.children.forEach((c) => walk(c, join(q, c.name))); };
			walk(k, join(p, k.name));
			// A container that lists its children draws only those.
			if (n.props.has("order")) n.props.set("order", (n.props.get("order") + " " + k.name).trim());
		}
	}
	for (const [p, r] of binds) {
		const n = ix.get(p);
		if (!n) { warn(`bind ${p}: no such node in the view`); continue; }
		if (r) applyProps(n, r, dix.get(p));
	}
	return m;
}

// USER: props the user changes in the window (what's typed, picked, opened
// or dragged). The window owns them unless a binding does: they're set
// when a node is made, and after that only if a binding controls them
// (controlled(path, prop)).
const USER = new Set(["value", "expanded", "size", "collapsed", "checked"]);

// The ctl lines between two models. types(type) gives a type's
// descriptor ({ defaults: Map, flags: Set }), for props that go away
// (back to their default) and bare words that do (a flag goes off; any
// other word, a variant or size, has no "off", so the node is made again).
function diff(a, b, types, controlled = () => true) {
	const out = [];
	const line = (verb, path, n, words, props, style) => {
		const at = attrs(words, props, style === null ? [] : style);
		let s = `${verb} ${n ? n.type + " " : ""}${path}${at.text ? "  " + at.text : ""}`;
		if (style !== null && style.length === 0 && verb === "set") s += "  :";
		out.push(at.bodies.length ? s + "\n" + at.bodies.join("\n") : s);
	};
	const make = (path, n) => {
		// order waits for the children it names.
		const props = new Map(n.props);
		const order = props.get("order");
		props.delete("order");
		line("new", path, n, n.words, props, n.style);
		for (const c of n.children) make(join(path, c.name), c);
		if (order !== undefined) out.push(`set ${path}  order=${quote(order)}`);
	};
	// node(path, x, y): false if y can't be reached from x by set.
	const node = (path, x, y) => {
		const t = types(y.type);
		const words = [], props = new Map();
		for (const w of x.words)
			if (!y.words.includes(w) && !y.props.has(w)) {
				if (!t.flags.has(w)) return false;
				props.set(w, "off");
			}
		for (const w of y.words) if (!x.words.includes(w)) words.push(w);
		const mine = (k) => !USER.has(k) || controlled(path, k);
		for (const [k, v] of y.props) if (x.props.get(k) !== v && k !== "order" && mine(k)) props.set(k, v);
		for (const k of x.props.keys())
			if (!y.props.has(k) && !y.words.includes(k) && mine(k)) props.set(k, t.defaults.get(k) ?? "");
		const style = x.style.join(" ") === y.style.join(" ") ? null : y.style;
		// Children: gone ones first, then the rest in order.
		const kids = [];
		const xs = new Map(x.children.map((c) => [c.name, c]));
		const ys = new Map(y.children.map((c) => [c.name, c]));
		for (const c of x.children) if (!ys.has(c.name)) kids.push(`delete ${join(path, c.name)}`);
		out.push(...kids);
		let added = false;
		const remade = new Set();
		for (const c of y.children) {
			const p = join(path, c.name), o = xs.get(c.name);
			if (!o) { make(p, c); added = true; continue; }
			if (o.type !== c.type || !node(p, o, c)) {
				out.push(`delete ${p}`);
				make(p, c);
				added = true;
				remade.add(c.name);
			}
		}
		if (words.length || props.size || style) line("set", path, null, words, props, style);
		// The order: what the host has after the deletes and news (news
		// append), against what's wanted.
		const yo = y.props.get("order");
		if (yo !== undefined) {
			if (yo !== x.props.get("order") || added) out.push(`set ${path}  order=${quote(yo)}`);
		} else {
			const want = y.children.map((c) => c.name);
			const got = [...x.children.map((c) => c.name).filter((n) => ys.has(n) && !remade.has(n)),
				...y.children.map((c) => c.name).filter((n) => !xs.has(n) || remade.has(n))];
			if (got.join(" ") !== want.join(" ") || (x.props.has("order") && !y.props.has("order")))
				out.push(`set ${path}  order=${quote(want.join(" "))}`);
		}
		return true;
	};
	if (!node(".", a.root, b.root)) out.push("# the root's words changed: restart to apply");
	const xo = new Map(a.over.map((o) => [o.name, o]));
	const yo = new Map(b.over.map((o) => [o.name, o]));
	for (const o of a.over) if (!yo.has(o.name)) out.push(`delete over/${o.name}`);
	for (const o of b.over) {
		const p = "over/" + o.name, x = xo.get(o.name);
		if (!x) make(p, o);
		else if (x.type !== o.type || !node(p, x, o)) { out.push(`delete ${p}`); make(p, o); }
	}
	return out;
}

// strip(live, def, want): the live window as a view definition, for
// `save`: nodes a children function made are left out, and so are the
// props and style a binding set, which get the definition's back.
function strip(live, def, want, bound, imperative = new Map()) {
	const dix = index(def), wix = index(want);
	const walk = (n, p) => {
		const d = dix.get(p);
		// What a binding or a direct write set, and what the user changes,
		// isn't design: the definition's own values go back.
		const bb = bound.get(p), ib = imperative.get(p);
		const b = { props: new Set([...(bb ? bb.props : []), ...(ib ? ib.props : []), ...USER]), style: bb ? bb.style : null };
		if (d) {
			for (const k of b.props) {
				n.words = n.words.filter((w) => w !== k);
				if (d.props.has(k)) n.props.set(k, d.props.get(k));
				else n.props.delete(k);
				if (d.words.includes(k)) n.words.push(k);
			}
			if (b.style === "all") n.style = [...d.style];
			else if (b.style)
				for (const w of b.style) {
					n.style = n.style.filter((x) => x !== w);
					if (d.style.includes(w)) n.style.push(w);
				}
		}
		n.children = n.children.filter((c) => {
			const q = join(p, c.name), w = wix.get(q);
			return !(w && w.owned && !dix.has(q));
		});
		n.children.forEach((c) => walk(c, join(p, c.name)));
		// An owned child listed in order: drop it from there too.
		if (n.props.has("order") && d && !d.props.has("order")) n.props.delete("order");
	};
	walk(live.root, ".");
	live.over.forEach((o) => walk(o, "over/" + o.name));
	return live;
}

// cloneModel(m): a copy no one else holds.
const cloneModel = (m) => ({ root: clone(m.root), over: m.over.map(clone) });

// without(m, p): m less the node at p (for making it again: reset).
function without(m, p) {
	const c = cloneModel(m);
	if (p.startsWith("over/") && p.split("/").length === 2) c.over = c.over.filter((o) => "over/" + o.name !== p);
	else {
		const i = p.lastIndexOf("/");
		const parent = index(c).get(i < 0 ? "." : p.slice(0, i));
		if (parent) parent.children = parent.children.filter((x) => x.name !== p.slice(i + 1));
	}
	return c;
}

export { compose, diff, h, index, strip, join, cloneModel, without, USER };
