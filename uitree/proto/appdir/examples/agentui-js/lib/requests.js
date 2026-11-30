// requests.js: what waits on you. The sidebar header's key button and its
// count, the requests sheet (a card per request), the answer dialog for a
// credential or trust request, and answering: approve, deny, dismiss, and
// a refresh's new value (the rotate dialog, shared with secrets.js).
// bin/requests(.awk), bin/answer(.awk), bin/approve, bin/decide, bin/rotate
// and handlers/over/{requests,answer,rotate} in agentui. The words are the
// discobox TUI's.

// A request's kind: its card's words and what answering it is.
const KINDS = {
	credential: { k: "credential request", icon: "key-round", act: "answer", res: "secret-requests" },
	trust: { k: "trust request", icon: "shield-check", act: "answer", res: "trust-requests" },
	refresh: { k: "refresh request", icon: "refresh-cw", act: "refresh", res: "secret-refresh-requests" },
	adoption: { k: "adoption request", icon: "users-round", act: "approve", res: "adoption-requests" },
	apiAccess: { k: "API access request", icon: "plug", act: "approve", res: "api-access-requests" },
};

export default (app, u, dbx, more) => {
	const { h } = app;

	// card(r): what a request's card says.
	function card(r) {
		const v = r.v, K = KINDS[r.kind];
		if (!K) return null;
		const sb = v.sandboxId || v.requesterSandboxId;
		const box = dbx.title(r.server, sb);
		const name = v.name || v.envName || "a credential";
		const c = { ...K, subj: "", line: "", wh: [], why: "" };
		if (r.kind === "credential") {
			const what = v.name && v.envName ? `${v.name} (${v.envName})` : name;
			c.subj = r.parts.includes("use") && r.parts.includes("delegate") ? `${name} · to use and to delegate` : r.parts.includes("delegate") && !r.parts.includes("use") ? `${name} · to delegate` : name;
			c.line = `Discobox “${box}” asked for “${what}”.`;
			if (r.parts.includes("use") && dbx.where(r, "use")) c.wh.push("This box: " + dbx.where(r, "use"));
			if (r.parts.includes("delegate") && dbx.where(r, "delegate")) c.wh.push("Its workers: " + dbx.where(r, "delegate"));
			c.why = v.justification ? "Purpose: " + v.justification : "";
		} else if (r.kind === "trust") {
			c.subj = "trust of " + v.host;
			c.line = `Discobox “${box}” asked to trust ${v.host}.`;
			c.why = v.justification ? "Reason (box's words): " + v.justification : "";
		} else if (r.kind === "refresh") {
			c.subj = v.secretName || v.secretId;
			c.line = `“${c.subj}” needs a new value: ${v.cause === "stale" ? "its value is past the lifetime it was given." : "an upstream refused its value."}`;
			c.why = `Needed by ${sb ? `“${box}”` : "the control plane"}.`;
		} else if (r.kind === "adoption") {
			const child = v.childName || dbx.title(r.server, v.childSandboxId);
			c.subj = "adoption of " + child;
			c.line = `Let “${v.requesterName || box}” lead “${child}”?${v.readOnly === "true" ? " The target has wider egress. The requesting box may only read it." : ""}`;
			c.why = v.justification ? "Reason (box's words): " + v.justification : "";
		} else {
			c.subj = "discobox API access";
			c.line = `Discobox “${box}” asked for discobox API access.`;
			c.why = v.justification ? "Reason (box's words): " + v.justification : "";
		}
		return c;
	}
	function btn(name, label, tag, words) { const b = h("button", name, { label, tag }); b.words = words.split(" "); return b; }
	const waiting = () => (app.data.requests || []).filter((r) => KINDS[r.kind]);

	app.bind("nav/header/reqs", () => ({ count: waiting().length }));
	app.bind("nav/header/reqs/btn", () => {
		const n = waiting().length;
		return { tooltip: n === 0 ? "Requests: nothing is waiting" : n === 1 ? "Requests: 1 waiting" : `Requests: ${n} waiting` };
	});
	app.bind("over/requests/body/sum", () => {
		const n = waiting().length;
		return { text: n === 0 ? "Nothing is waiting." : n === 1 ? "1 waiting on you" : `${n} waiting on you` };
	});
	app.children("over/requests/body/list/cards", () => {
		const rs = waiting();
		if (!rs.length) return [h("text", "none", { text: "Nothing is waiting. Requests from your discoboxes show here.", style: "text-sm text-color=muted-foreground py=24 text-center" })];
		// A card is named by its request, so one going doesn't redraw
		// those after it.
		return rs.map((r) => {
			const c = card(r), t = `${r.server}:${r.key}`;
			return h("div", `${r.server}-${r.key}`, { style: "v-flex gap=6 p=12 rounded-lg border-1 border-color=border" }, [
				h("div", "h", { style: "h-flex items-center gap=8" }, [
					h("icon", "i", { name: c.icon, style: "text-color=muted-foreground flex-shrink-0" }),
					h("text", "k", { text: c.k, style: "text-xs font-medium text-color=muted-foreground flex-1" }),
					h("text", "at", { text: `${u.ago(r.v.createdAt)} · ${r.server}`, style: "text-xs text-color=muted-foreground" }),
				]),
				h("text", "s", { text: c.subj, style: "text-sm font-semibold" }),
				h("text", "l", { text: c.line, style: "text-xs" }),
				...c.wh.map((w, j) => h("text", "w" + (j + 1), { text: w, style: "text-xs font-family=Hack text-color=muted-foreground" })),
				c.why && h("text", "y", { text: c.why, style: "text-xs text-color=muted-foreground" }),
				h("div", "a", { style: "h-flex justify-end gap=6 pt=4" }, [
					c.act === "refresh" ? btn("no", "Dismiss", `req:dismiss:${t}`, "outline sm") : btn("no", "Deny", `req:deny:${t}`, "outline sm"),
					c.act === "answer" ? btn("go", "Answer…", `req:answer:${t}`, "primary sm")
						: c.act === "refresh" ? btn("go", "Refresh…", `req:refresh:${t}`, "primary sm")
							: btn("go", "Approve", `req:approve:${t}`, "primary sm"),
				]),
			]);
		});
	});
	// The key button: the sheet, drawn fresh.
	app.on("click", "nav/header/reqs/btn", () => {
		dbx.loadRequests();
		u.open("requests");
	});

	// decide(verb, r, args): answer a request on its own resource; say how
	// it went, and read the inbox again. Fails (false) if refused.
	function decide(verb, r, args = []) {
		const K = KINDS[r.kind];
		if (!K) { u.notify("error", "Unknown kind of request: " + r.kind); return false; }
		const id = r.v.id;
		const dir = `${r.dir}/${K.res}`;
		// A refresh request has no GET of its own: list them first.
		if (!app.isDir(`${dir}/${id}`)) app.ls(dir);
		const err = u.dbxctl(`${dir}/${id}/ctl`, [verb, ...args].join(" "));
		if (err) { u.notify("error", `Could not ${verb}: ${err}`); return false; }
		const subj = (card(r).subj || id).replace(/ · .*/, "");
		u.notify("success", verb === "dismiss" ? `Dismissed the refresh of ${subj}` : verb === "deny" ? `Denied ${subj}` : `Approved ${subj}`);
		u.poke(`${r.dir}/approval-requests/ctl`, "refresh");
		dbx.loadRequests();
		return true;
	}
	const find = (srv, key) => (app.data.requests || []).find((r) => r.server === srv && r.key === key);

	app.on("click", "#req:*", (ev) => {
		const [, verb, srv, key] = ev.key.split(":");
		if (verb === "secrets") { u.close("requests"); return more.openSecrets(); }
		const r = find(srv, key);
		if (!r) { u.notify("info", "That request is no longer waiting"); return dbx.loadRequests(); }
		// The dialog made afresh: no field keeps what was picked for the
		// last request.
		if (verb === "answer") { if (answer(r)) { app.reset("over/answer"); u.open("answer"); } }
		else if (verb === "refresh") rotate({ mode: "refresh", srv, dir: r.dir, sec: r.v.secretId, req: r });
		else decide(verb, r);
	});

	// ---- The answer dialog ----

	// The project's secrets that may answer a credential request, and
	// where each may be sent.
	function secretsOf(dir) {
		return u.dirs(`${dir}/secrets`).map((id) => {
			const hosts = [];
			for (const r of u.dirs(`${dir}/secrets/${id}/routes`))
				for (const x of u.list(u.field(`${dir}/secrets/${id}/routes/${r}/hosts`)).split(", ")) if (x && !hosts.includes(x)) hosts.push(x);
			return { id, name: u.field(`${dir}/secrets/${id}/name`), type: u.field(`${dir}/secrets/${id}/type`), hosts };
		});
	}
	// covers: whether a secret may be sent to host: an exact name, *, or
	// *.suffix for a name strictly beneath it.
	function covers(s, host) {
		if (s.hosts.includes(host) || s.hosts.includes("*")) return true;
		for (let x = host; x.includes("."); ) { x = x.slice(x.indexOf(".") + 1); if (s.hosts.includes("*." + x)) return true; }
		return false;
	}

	// answer(r): data.answer, what the dialog shows for r. A trust request
	// also reads its certificates.
	function answer(r) {
		const d = { r, binds: r.add === "true" ? "add" : "replace" };
		const o = `${r.dir}/approval-requests/${r.key}/${r.kind}`;
		if (!app.isDir(o)) { u.notify("info", "That request is no longer waiting"); return false; }
		if (r.kind === "credential") {
			const hosts = [];
			for (const p of r.parts) for (const rt of r.routes[p] || []) for (const x of u.list(rt.hosts).split(", ")) if (x && !hosts.includes(x)) hosts.push(x);
			const name = r.v.name || r.v.envName;
			const ok = secretsOf(r.dir).filter((s) => hosts.every((x) => covers(s, x)));
			d.secrets = [...ok.filter((s) => s.name === name), ...ok.filter((s) => s.name !== name)];
		} else if (r.kind === "trust") {
			const cert = (p) => ({ isCA: u.field(`${p}/isCA`), selfSigned: u.field(`${p}/selfSigned`), sha256: u.field(`${p}/sha256`), spki: u.field(`${p}/spkiSha256`), subject: u.field(`${p}/subject`) });
			d.chain = u.dirs(`${o}/observedChain`).sort((a, b) => a - b).map((n) => cert(`${o}/observedChain/${n}`));
			d.ca = app.isDir(`${o}/suppliedCA`) ? cert(`${o}/suppliedCA`) : null;
		} else return false;
		app.data.answer = d;
		return true;
	}
	app.on("change", "over/answer/body/f/bind/in", (ev) => { app.data.answer = { ...app.data.answer, binds: ev.value }; });

	const field = (name, label, desc, kids) => h("field", name, desc ? { label, description: desc } : { label }, kids);
	// A select's items go before its value: one updated in place refuses a
	// value its old items don't have.
	const select = (name, items, value, extra = {}) => h("select", name, { ...extra, items: items.map((x) => x.join("\t")).join("\n"), value });
	const ACTIONS = () => h("div", "actions", { style: "h-flex justify-end gap=8 pt=8" }, [
		btn("cancel", "Cancel", "ans:cancel", "outline"), btn("deny", "Deny", "ans:deny", "outline"), btn("ok", "Approve", "ans:approve", "primary"),
	]);
	// btn: a button with bare words (its variant, its size).

	app.bind("over/answer", () => {
		const d = app.data.answer;
		if (!d) return null;
		const v = d.r.v;
		if (d.r.kind === "trust") return { title: `Trust ${v.host}?`, description: "Trust is for this host and this box only, and always expires.", width: 600 };
		return { title: "Credential request", description: null, width: 660 };
	});
	app.children("over/answer", () => {
		const d = app.data.answer;
		if (!d) return [];
		const r = d.r, v = r.v;
		const box = dbx.title(r.server, v.sandboxId);
		const asked = u.ago(v.createdAt);
		const name = v.name || v.envName;
		const body = [];
		if (r.kind === "credential") {
			const what = v.name && v.envName ? `${v.name} (${v.envName})` : name;
			body.push(h("text", "ask", { text: `Discobox “${box}” asked for “${what}”.`, style: "text-sm" }));
			body.push(h("text", "at", { text: `On ${r.server}${asked ? " · asked " + asked : ""}${v.ttlSeconds ? " · for " + u.dur(v.ttlSeconds) : ""}`, style: "text-xs text-color=muted-foreground" }));
			for (const p of r.parts) {
				const w = dbx.where(r, p);
				body.push(h("div", p, { style: "v-flex gap=2 px=10 py=8 rounded-md bg=muted" }, [
					h("text", "h", { text: p === "use" ? `Access for this box, in ${v.envName || "its variable"}` : "Access for its workers: to give it to the discoboxes it creates", style: "text-xs font-semibold" }),
					h("text", "r", { text: w || "no routes named: the secret's own", style: "text-xs font-family=Hack" }),
				]));
			}
			if (v.justification) body.push(h("text", "why", { text: "Purpose: " + v.justification, style: "text-xs text-color=muted-foreground" }));
			const creds = d.secrets.length ? d.secrets.map((s) => [s.id, `${s.name} · ${s.hosts.length ? s.hosts.join(", ") : "sent nowhere"}`]) : [["-", "No compatible saved credential: add one in Secrets"]];
			const life = v.ttlSeconds ? Number(v.ttlSeconds) : 3600;
			const lifes = [];
			if (v.ttlSeconds) lifes.push([life, `${u.dur(life)} · requested`]);
			for (const p of [900, 3600, 28800, 86400, 604800, 2592000]) if (!(p === life && v.ttlSeconds)) lifes.push([p, u.dur(p)]);
			lifes.push([0, "forever · within the secret's limit"]);
			const form = [
				field("cred", "Credential", "Approving gives the box a sentinel for it, never its value.", [select("in", creds, creds[0][0], { searchable: true })]),
				field("life", "Lifetime", "", [select("in", lifes, String(life))]),
			];
			if (r.parts.includes("use")) form.push(field("bind", "Existing bindings", "", [select("in", [["replace", "Replace existing bindings"], ["add", "Append to existing bindings"]], d.binds)]));
			for (const p of r.parts)
				form.push(field(p, p === "use" ? "This box" : "Its workers", "", [h("div", "x", { style: "h-flex items-center gap=12" }, [
					h("radio-group", "dec", { dir: "row", items: "approve\tApprove\ndeny\tDeny", value: "approve" }),
					select("scope", [["routes", "Requested routes"], ["hosts", "Requested hosts · any method and path"], ["anywhere", "Anywhere · limited by credential scope"]], "routes"),
				])]));
			body.push(h("form", "f", { labels: "side", "label-width": 150 }, form));
			let e = "";
			if (r.parts.includes("use")) e = d.binds === "add" ? `Approving adds these routes alongside the existing rules for “${name}” in this box.` : `Approving replaces any existing rules for “${name}” in this box, across all variables.`;
			if (r.parts.includes("delegate")) e += `${e ? " " : ""}Approval replaces its workers' rules for ${name}.`;
			body.push(h("text", "effect", { text: e + " An answer decides every part; Deny leaves the box as it is.", style: "text-xs text-color=muted-foreground" }));
		} else {
			const host = v.host;
			body.push(h("text", "ask", { text: `Discobox “${box}” asked to trust ${host}.`, style: "text-sm" }));
			body.push(h("text", "at", { text: `On ${r.server}${asked ? " · asked " + asked : ""}`, style: "text-xs text-color=muted-foreground" }));
			if (v.justification) body.push(h("text", "why", { text: "Reason (box's words): " + v.justification, style: "text-xs text-color=muted-foreground" }));
			// The pins: the CA the agent supplied, each CA in the chain from
			// its end, then the leaf's key. The default is the server's.
			const pins = [];
			let def = "";
			if (d.ca && d.ca.sha256) { pins.push([`ca:${d.ca.sha256}`, `Trust by the CA the agent supplied · ${d.ca.subject}`]); def = `ca:${d.ca.sha256}`; }
			for (const c of [...d.chain].reverse()) {
				if (c.isCA !== "true") continue;
				pins.push([`ca:${c.sha256}`, `Trust by its CA · ${c.subject}`]);
				if (!def && c.selfSigned === "true") def = `ca:${c.sha256}`;
			}
			if (d.chain.length) {
				pins.push([`leaf-spki:${d.chain[0].spki}`, "Trust by its key · breaks when the host rotates its key"]);
				if (!def) def = `leaf-spki:${d.chain[0].spki}`;
			}
			if (!pins.length) { pins.push(["-", "The host showed no certificate"]); def = "-"; }
			const chain = [...d.chain].reverse().map((c) => c.subject).join(" ← ");
			if (chain) body.push(h("text", "chain", { text: "It showed: " + chain, style: "text-xs font-family=Hack text-color=muted-foreground" }));
			const g = Number(v.grantTTLSeconds) || 0;
			const durs = [];
			if (g > 0 && g <= 2592000 && ![3600, 86400, 604800, 2592000].includes(g)) durs.push([g, `${u.dur(g)} · asked`]);
			for (const [s, w] of [[3600, "1 hour"], [86400, "1 day"], [604800, "1 week"], [2592000, "1 month"]]) durs.push([s, w + (g === s ? " · asked" : "")]);
			body.push(h("form", "f", { labels: "side", "label-width": 150 }, [
				field("pin", "Trust by", "", [select("in", pins, def)]),
				field("dur", "Duration", "", [select("in", durs, String(g > 0 && g <= 2592000 ? g : 3600))]),
			]));
			body.push(h("text", "effect", { text: `This box may connect to ${host} using this trust for the time chosen. Trust always expires. Deny leaves this host refused; other hosts and boxes are unaffected.`, style: "text-xs text-color=muted-foreground" }));
		}
		return [h("div", "body", { style: "v-flex gap=12" }, body), ACTIONS()];
	});

	// approve(d): the verb and k=v words an approval sends, from the form,
	// or null (and a notification) if it can't be sent.
	function approve(d) {
		const r = d.r, F = "over/answer/body/f";
		const val = (f) => u.value(`${F}/${f}/in`);
		if (r.kind === "trust") {
			const pin = val("pin").split(":");
			if (pin.length !== 2 || pin[0] === "-") { u.notify("error", "The host showed no certificate to pin"); return null; }
			return ["approve", `pin.kind=${pin[0]}`, `pin.sha256=${pin[1]}`, `grantTTLSeconds=${val("dur")}`];
		}
		const part = (p, k) => u.value(`${F}/${p}/x/${k}`);
		if (!r.parts.some((p) => part(p, "dec") === "approve")) return ["deny"];
		const sec = val("cred");
		if (!sec || sec === "-") { u.notify("error", "Pick a saved credential to approve with (add one in Secrets)"); return null; }
		const out = ["approve", `secretId=${sec}`];
		for (const p of r.parts) {
			const dec = part(p, "dec");
			out.push(`${p}.decision=${dec}`);
			if (dec === "approve") out.push(`${p}.ttlSeconds=${val("life")}`, `${p}.scope=${part(p, "scope")}`);
		}
		if (r.parts.includes("use") && part("use", "dec") === "approve") {
			const as = val("bind");
			out.push(`use.as=${as}`);
			// Replacing: the box's own binding of another secret that
			// delivers the variable now.
			if (as === "replace")
				for (const b of u.dirs(`${r.dir}/secret-bindings`)) {
					const f = (x) => u.field(`${r.dir}/secret-bindings/${b}/${x}`);
					if (f("targetId") === r.v.sandboxId && f("targetKind") === "sandbox" && f("envVar") === r.v.envName && f("use") === "true" && f("adds") !== "true" && f("secretId") !== sec)
						out.push(`use.replaces=${b}`);
				}
		}
		return out;
	}
	app.on("click", "#ans:*", (ev) => {
		const d = app.data.answer;
		if (ev.key === "ans:cancel" || !d) return u.close("answer");
		let words = ["deny"];
		if (ev.key === "ans:approve") { words = approve(d); if (!words) return; }
		if (decide(words[0], d.r, words.slice(1))) u.close("answer");
	});

	// ---- The value dialog: a refresh's new value, or a replaced one ----

	// rotate({ mode: refresh|replace, srv, dir, sec, req }).
	function rotate(x) {
		if (x.mode === "refresh" && !app.isDir(`${x.dir}/approval-requests/${x.req.key}/refresh`)) return u.notify("info", "That request is no longer waiting");
		if (!x.dir || !app.isDir(`${x.dir}/secrets/${x.sec}`)) return u.notify("error", "Its secret is gone");
		if (u.field(`${x.dir}/secrets/${x.sec}/type`) === "oauth")
			return u.notify("warning", "Replacing an OAuth credential means its access token too: use the discobox CLI (discobox admin secret update)");
		const name = u.field(`${x.dir}/secrets/${x.sec}/name`);
		const why = x.mode === "refresh" ? (x.req.v.cause === "stale" ? "its value is past the lifetime it was given" : "an upstream refused its value") : "";
		app.data.rotate = {
			...x, req: x.req ? { server: x.req.server, key: x.req.key, kind: x.req.kind, dir: x.req.dir, v: x.req.v } : null, name,
			title: `${x.mode === "refresh" ? "Refresh" : "Replace the value of"} ${name}?`,
			d: x.mode === "refresh" ? `“${name}” on ${x.srv} needs a new value: ${why}.` : `A new value for “${name}” on ${x.srv}.`,
		};
		app.reset("over/rotate");
		u.open("rotate");
	}
	app.bind("over/rotate", () => { const r = app.data.rotate; return r ? { title: r.title } : null; });
	app.bind("over/rotate/d", () => ({ text: (app.data.rotate || {}).d || "" }));
	app.bind("over/rotate/actions/dismiss", () => ({ style: { hidden: (app.data.rotate || {}).mode !== "refresh" } }));
	app.bind("over/rotate/actions/ok", () => ({ label: (app.data.rotate || {}).mode === "refresh" ? "Refresh" : "Replace" }));
	const clearValue = () => u.setValue("over/rotate/f/value/in", "");
	app.on("close", "over/rotate", clearValue);
	app.on("click", "#rot:*", (ev) => {
		const r = app.data.rotate;
		if (ev.key === "rot:cancel" || !r) { clearValue(); return u.close("rotate"); }
		if (ev.key === "rot:dismiss") {
			clearValue();
			if (decide("dismiss", r.req)) u.close("rotate");
			return;
		}
		// The value is read now, sent, and cleared: it's in this function
		// and the ctl line, nowhere else.
		const secret = u.value("over/rotate/f/value/in");
		clearValue();
		if (!secret) return u.notify("warning", "Paste the new value first");
		const err = r.mode === "refresh"
			? u.dbxctl(`${r.dir}/secrets/${r.sec}/ctl`, `refresh ${app.quote("value=" + secret)} via=entered requestId=${r.req.v.id}`)
			: u.dbxctl(`${r.dir}/secrets/${r.sec}/ctl`, `patch ${app.quote("value.token=" + secret)}`);
		if (err) return u.notify("error", `Could not write the value of ${r.name}: ${err}`, secret);
		u.close("rotate");
		if (r.mode === "refresh") {
			u.notify("success", "Refreshed " + r.name);
			u.poke(`${r.dir}/approval-requests/ctl`, "refresh");
			dbx.loadRequests();
		} else u.notify("success", "Replaced the value of " + r.name);
		if (u.isOpen("secrets")) more.reloadSecrets();
	});

	return { rotate };
};
