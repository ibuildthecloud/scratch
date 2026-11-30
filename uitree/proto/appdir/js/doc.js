// doc.js: uitree's document format (core.md § Documents) and its one
// quoting rule (§ Words and quoting), as JS values.
//
// A node is { type, name, words: [..], props: Map(name -> string),
// style: [..], children: [..] }. Props keep the order they were written in,
// and so do children, which is the order the host prints and draws them.

// tokenize(s): Plan 9 tokenize. Words are split on blanks; '…' quotes,
// with '' for a quote, and can start mid-word (tooltip='a b'). Returns
// [{ t, q }]: the word and whether any of it was quoted.
function tokenize(s) {
	const out = [];
	let i = 0;
	const n = s.length;
	while (i < n) {
		while (i < n && (s[i] === " " || s[i] === "\t")) i++;
		if (i >= n) break;
		let t = "", q = false;
		while (i < n && s[i] !== " " && s[i] !== "\t") {
			if (s[i] === "'") {
				q = true;
				i++;
				for (;;) {
					if (i >= n) throw new Error("unterminated quote");
					if (s[i] === "'") {
						if (s[i + 1] === "'") { t += "'"; i += 2; continue; }
						i++;
						break;
					}
					t += s[i++];
				}
			} else t += s[i++];
		}
		out.push({ t, q });
	}
	return out;
}

// quote(v): v as one word, quoted only if it must be.
function quote(v) {
	v = String(v);
	if (v !== "" && !/[\s'=]/.test(v) && v !== ":" && !v.startsWith("<<")) return v;
	return "'" + v.replace(/'/g, "''") + "'";
}

// parseLine(s): a document line or a ctl line's words, after its leading
// words: { words, props, style, here: [prop...] }. A prop whose value is
// <<TAG (unquoted) takes a here-value; `here` lists them in order with
// their tags.
function parseAttrs(toks) {
	const words = [], props = new Map(), style = [], here = [], layout = [];
	let inStyle = false;
	for (const { t, q } of toks) {
		if (inStyle) { style.push(t); continue; }
		if (t === ":" && !q) { inStyle = true; continue; }
		const eq = t.indexOf("=");
		if (eq > 0) {
			const k = t.slice(0, eq), v = t.slice(eq + 1);
			layout.push("p " + k);
			if (v.startsWith("<<") && /^<<[A-Za-z0-9_]+$/.test(v)) {
				here.push({ prop: k, tag: v.slice(2) });
				props.set(k, "");
			} else props.set(k, v);
		} else { words.push(t); layout.push("w " + t); }
	}
	return { words, props, style, here, layout };
}

// parse(text): a document's roots. Throws on a malformed one, with the line.
function parse(text) {
	const lines = text.split("\n");
	if (lines.length && lines[lines.length - 1] === "") lines.pop();
	const roots = [], stack = [];
	for (let i = 0; i < lines.length; i++) {
		const line = lines[i];
		if (/^\s*$/.test(line)) continue;
		const ind = line.match(/^ */)[0].length;
		if (ind % 2) throw new Error(`line ${i + 1}: odd indent`);
		const depth = ind / 2;
		let toks;
		try { toks = tokenize(line); } catch (e) { throw new Error(`line ${i + 1}: ${e.message}`); }
		if (toks.length < 2) throw new Error(`line ${i + 1}: want TYPE NAME`);
		const a = parseAttrs(toks.slice(2));
		const node = { type: toks[0].t, name: toks[1].t, words: a.words, props: a.props, style: a.style, children: [], layout: a.layout };
		for (const h of a.here) {
			const body = [];
			for (i++; ; i++) {
				if (i >= lines.length) throw new Error(`no ${h.tag} line ends ${h.prop}`);
				if (lines[i] === h.tag) break;
				body.push(lines[i]);
			}
			node.props.set(h.prop, body.join("\n"));
		}
		if (depth === 0) { roots.push(node); stack.length = 0; stack.push(node); continue; }
		if (depth > stack.length) throw new Error(`line ${i + 1}: indent skips a level`);
		stack.length = depth;
		stack[depth - 1].children.push(node);
		stack.push(node);
	}
	return roots;
}

// attrs(words, props, style, layout): the words of a line after TYPE
// NAME, two spaces between groups as the host prints them, and the
// here-value bodies that follow it ([] if none). layout, from parse, keeps
// the order the line had; what it doesn't list follows, words first.
function attrs(words, props, style, layout = []) {
	const parts = [], bodies = [];
	const order = [];
	for (const l of layout) {
		const x = l.slice(2);
		if (l[0] === "w" ? words.includes(x) : props.has(x)) order.push(l);
	}
	for (const w of words) if (!order.includes("w " + w)) order.push("w " + w);
	for (const k of props.keys()) if (!order.includes("p " + k)) order.push("p " + k);
	for (const l of order) {
		const k = l.slice(2);
		if (l[0] === "w") { parts.push(k); continue; }
		const v = props.get(k);
		if (v.includes("\n")) {
			let tag = "END", n = 1;
			const lines = v.split("\n");
			while (lines.includes(tag)) tag = "END" + ++n;
			parts.push(`${k}=<<${tag}`);
			bodies.push(v + "\n" + tag);
		} else parts.push(`${k}=${quote(v)}`);
	}
	if (style.length) parts.push(": " + style.join(" "));
	return { text: parts.join("  "), bodies };
}

// serialize(node, depth): the node and its subtree as document lines.
function serialize(node, depth = 0) {
	const pad = "  ".repeat(depth);
	const a = attrs(node.words, node.props, node.style, node.layout);
	let s = pad + node.type + " " + node.name + (a.text ? "  " + a.text : "") + "\n";
	for (const b of a.bodies) s += b + "\n";
	for (const c of node.children) s += serialize(c, depth + 1);
	return s;
}

function clone(n) {
	return { type: n.type, name: n.name, words: [...n.words], props: new Map(n.props), style: [...n.style], children: n.children.map(clone), owned: n.owned, layout: n.layout };
}

// parseEvent(line): an event line (core.md § Events) as an object.
function parseEvent(line) {
	const toks = tokenize(line).map((x) => x.t);
	const ev = { name: toks[0], key: toks[1], path: toks[2], attrs: {}, line };
	for (const t of toks.slice(3)) {
		const eq = t.indexOf("=");
		if (eq > 0) ev.attrs[t.slice(0, eq)] = t.slice(eq + 1);
	}
	ev.win = ev.attrs.win;
	ev.seq = Number(ev.attrs.seq);
	ev.value = ev.attrs.value;
	return ev;
}

export { tokenize, quote, parse, serialize, attrs, clone, parseEvent, parseAttrs };
