// secrets.js: the secrets dialog (a server's default project's secrets:
// never a value, the API has none to give), a new secret, a secret's
// bindings, deleting a secret or unbinding (asked first in the confirm
// dialog). bin/secrets(.awk), bin/bindings(.awk), bin/opensecrets and
// handlers/over/{secrets,newsecret,bindings,confirm} in agentui.
//
// state.secretsServer is the server it shows; data.secrets its rows,
// data.bindings the bindings dialog's, data.confirm what OK will do.

export default (app, u, dbx, rq) => {
	const cell = (s) => String(s || "").replace(/\t/g, " ");

	// The server to show: the last picked, else the primary, else the first.
	function server(want) {
		const srvs = app.data.servers || [];
		let s = want || app.state.secretsServer;
		if (!s || !srvs.includes(s)) {
			s = srvs.find((x) => app.read(`${u.D}/servers/${x}/primary`) === "true") || srvs[0];
		}
		return s;
	}

	function load(want) {
		const s = server(want);
		app.state.secretsServer = s;
		const p = s && u.defproj(s);
		if (!p) { app.data.secrets = { server: s, none: true, rows: [] }; return; }
		const f = (x) => u.field(x);
		// Who holds each: the project's bindings.
		const titles = (id) => dbx.title(s, id);
		const hc = {};
		for (const h of u.dirs(`${p}/harness-configs`)) hc[h] = f(`${p}/harness-configs/${h}/name`);
		const binds = u.dirs(`${p}/secret-bindings`).map((b) => ({ secretId: f(`${p}/secret-bindings/${b}/secretId`), kind: f(`${p}/secret-bindings/${b}/targetKind`), target: f(`${p}/secret-bindings/${b}/targetId`) }));
		const asked = new Set(u.dirs(`${p}/approval-requests`).filter((r) => r.startsWith("refresh-")).map((r) => f(`${p}/approval-requests/${r}/refresh/secretId`)));
		const rows = u.dirs(`${p}/secrets`).map((id) => {
			const v = (x) => f(`${p}/secrets/${id}/${x}`);
			const to = [];
			for (const r of u.dirs(`${p}/secrets/${id}/routes`).sort((a, b) => a - b)) {
				const hst = u.list(f(`${p}/secrets/${id}/routes/${r}/hosts`)) + (f(`${p}/secrets/${id}/routes/${r}/blocked`) === "true" ? " (blocked)" : "");
				if (hst && !to.includes(hst)) to.push(hst);
			}
			const mine = binds.filter((b) => b.secretId === id);
			const who = [];
			for (const b of mine) {
				const w = b.kind === "sandbox" ? titles(b.target) : b.kind === "project" ? "every discobox" : b.kind === "harnessConfig" ? "harness " + (hc[b.target] || b.target) : b.target;
				if (!who.includes(w)) who.push(w);
			}
			const bind = mine.length === 0 ? "—" : `${mine.length === 1 ? "1 binding" : mine.length + " bindings"} · ${who.slice(0, 2).join(", ")}${who.length > 2 ? ` and ${who.length - 2} more` : ""}`;
			const st = v("staleAt");
			let val = v("type") === "oauth" ? "renews itself" : st && u.epoch(st) <= u.now() ? "stale " + u.ago(st) : st ? "stale " + u.within(st) : "never goes stale";
			if (asked.has(id)) val += " · refresh asked";
			const upd = v("valueUpdatedAt") || v("updatedAt");
			if (upd) val += " · set " + u.ago(upd);
			const lim = Number(v("maxBindingTTLSeconds")) === 0 ? "no limit" : "at most " + u.dur(v("maxBindingTTLSeconds"));
			return { id, name: v("name"), type: v("type"), format: v("format") || "from the value", to: to.join("; ") || "sent nowhere", bind, val, lim, made: v("createdAt") ? u.ago(v("createdAt")) : "" };
		}).sort((a, b) => a.name.toLowerCase().localeCompare(b.name.toLowerCase()));
		app.data.secrets = { server: s, rows };
	}

	app.bind("over/secrets/top/srv", () => ({
		items: (app.data.servers || []).map((s) => `${s}\t${s}`).join("\n"),
		value: (app.data.secrets || {}).server || "",
	}));
	app.bind("over/secrets/top/n", () => {
		const d = app.data.secrets || {};
		const n = (d.rows || []).length;
		return { text: d.none ? `No default project on ${d.server}` : n === 0 ? "No secrets in this project yet: New secret stores one." : n === 1 ? "1 secret" : `${n} secrets` };
	});
	app.bind("over/secrets/list", () => ({
		rows: ((app.data.secrets || {}).rows || []).map((r) => [r.id, cell(r.name), r.type, cell(r.format), cell(r.to), cell(r.bind), r.val, r.lim, r.made].join("\t")).join("\n"),
	}));

	function openSecrets() {
		load();
		app.reset("over/secrets");
		u.open("secrets");
	}
	// While it shows, a change to its server's secrets or bindings redraws
	// it, at most every 2s (a listing loading is an event per entry).
	app.effect("secrets follow", () => {
		if (!app.data.secretsDirty) return;
		app.after(2000, "secrets redraw", () => { if (u.isOpen("secrets")) load(); });
	});
	app.on("change", "over/secrets/top/srv", (ev) => {
		if (ev.value) { load(ev.value); u.setValue("over/secrets/list", ""); }
	});

	// The picked secret, or a notification asking for one.
	function picked() {
		const d = app.data.secrets || {};
		const id = u.value("over/secrets/list").split(/\s+/)[0];
		const p = d.server && u.defproj(d.server);
		if (!id || !p || !app.isDir(`${p}/secrets/${id}`)) { u.notify("info", "Pick a secret in the list first"); return null; }
		return { srv: d.server, dir: p, id, name: u.field(`${p}/secrets/${id}/name`) };
	}

	app.on("click", "#sec:*", (ev) => {
		const d = app.data.secrets || {};
		switch (ev.key) {
		case "sec:done": return u.close("secrets");
		case "sec:new": {
			if (!d.server || !u.defproj(d.server)) return u.notify("info", `${d.server} has no default project`);
			app.data.newsecret = { server: d.server };
			// A fresh form: the view's defaults.
			app.reset("over/newsecret");
			return u.open("newsecret");
		}
		case "sec:rotate": { const s = picked(); if (s) rq.rotate({ mode: "replace", srv: s.srv, dir: s.dir, sec: s.id }); return; }
		case "sec:bindings": { const s = picked(); if (!s) return; loadBindings(s.srv, s.id); app.reset("over/bindings"); return u.open("bindings"); }
		case "sec:delete": {
			const s = picked();
			if (!s) return;
			const n = u.dirs(`${s.dir}/secret-bindings`).filter((b) => u.field(`${s.dir}/secret-bindings/${b}/secretId`) === s.id).length;
			app.data.confirm = { what: "delete-secret", srv: s.srv, id: s.id, title: "Delete secret", ok: "Delete",
				d: `Delete “${s.name}” from ${s.srv}? Its live bindings (${n}) are all taken back, and a discobox holding a sentinel for it keeps a placeholder that now resolves to nothing.` };
			return u.open("confirm");
		}
		}
	});

	// ---- A new secret ----

	app.bind("over/newsecret", () => ({ title: `New secret on ${(app.data.newsecret || {}).server || ""}` }));
	const clearNew = () => app.ctl(["value", "name", "to", "format"].map((f) => `set over/newsecret/f/${f}/in value=''`));
	app.on("close", "over/newsecret", clearNew);
	app.on("click", "#new:*", (ev) => {
		if (ev.key === "new:cancel") { app.ctl("set over/newsecret/f/value/in value=''"); return u.close("newsecret"); }
		const s = (app.data.newsecret || {}).server, p = s && u.defproj(s);
		const val = (f) => u.value(`over/newsecret/f/${f}/in`);
		// The value is read now, sent, and cleared.
		const secret = val("value");
		app.ctl("set over/newsecret/f/value/in value=''");
		const name = val("name"), to = val("to").trim().split(/\s+/).filter(Boolean);
		if (!name || !to.length || !secret) return u.notify("warning", "A secret needs a name, where it may be sent, and its value");
		const hosts = to.map((x) => JSON.stringify(x.replace(/["\\]/g, ""))).join(",");
		const args = [`name=${app.quote(name)}`, "type=token", `routes=[{"hosts":[${hosts}]}]`, `maxBindingTTLSeconds=${val("limit")}`];
		if (val("lasts") !== "0") args.push(`ttlSeconds=${val("lasts")}`);
		if (val("format")) args.push(`format=${app.quote(val("format"))}`);
		if (val("raw") === "on") args.push("allowRaw=true");
		const err = u.dbxctl(`${p}/secrets/ctl`, `new ${args.join(" ")} value.token=${app.quote(secret)}`);
		if (err) return u.notify("error", `Could not create ${name}: ${err}`, secret);
		clearNew();
		u.close("newsecret");
		u.notify("success", `Created ${name} on ${s}`);
		u.poke(`${p}/secrets/ctl`, "refresh");
		load(s);
	});

	// ---- A secret's bindings ----

	function loadBindings(srv, sec) {
		const p = u.defproj(srv);
		if (!p || !app.isDir(`${p}/secrets/${sec}`)) { app.data.bindings = null; return u.notify("info", "That secret is gone"); }
		const f = (x) => u.field(x);
		const hc = {};
		for (const h of u.dirs(`${p}/harness-configs`)) hc[h] = f(`${p}/harness-configs/${h}/name`);
		const rows = u.dirs(`${p}/secret-bindings`).filter((b) => f(`${p}/secret-bindings/${b}/secretId`) === sec).map((b) => {
			const v = (x) => f(`${p}/secret-bindings/${b}/${x}`);
			const use = v("use") === "true", give = v("delegate") === "true";
			let how = v("raw") && v("raw") !== "none" ? "the value itself" : use && give ? "uses, and given on" : give ? "given on" : "a sentinel";
			if (v("parentId")) how += " · handed on";
			const k = v("targetKind"), t = v("targetId");
			const who = k === "sandbox" ? "discobox " + dbx.title(srv, t) : k === "project" ? "every discobox in the project" : k === "harnessConfig" ? "harness " + (hc[t] || t) : `${k} ${t}`;
			const e = v("expiresAt");
			return { id: b, v: v("envVar") || "—", how, who, lapse: !e ? "never" : u.epoch(e) <= u.now() ? "lapsed " + u.ago(e) : u.within(e) };
		});
		app.data.bindings = { srv, sec, name: f(`${p}/secrets/${sec}/name`), rows };
	}
	app.bind("over/bindings", () => ({ title: `Bindings of ${(app.data.bindings || {}).name || ""}` }));
	app.bind("over/bindings/sum", () => {
		const n = ((app.data.bindings || {}).rows || []).length;
		return { text: n === 0 ? "Nothing is bound to it." : n === 1 ? "1 binding stands on it." : `${n} bindings stand on it.` };
	});
	app.bind("over/bindings/list", () => ({ rows: ((app.data.bindings || {}).rows || []).map((r) => [r.id, cell(r.v), r.how, cell(r.who), r.lapse].join("\t")).join("\n") }));
	app.on("click", "#bnd:*", (ev) => {
		const b = app.data.bindings;
		if (ev.key === "bnd:done" || !b) return u.close("bindings");
		const id = u.value("over/bindings/list").split(/\s+/)[0];
		const r = id && b.rows.find((x) => x.id === id);
		if (!r) return u.notify("info", "Pick a binding in the list first");
		app.data.confirm = { what: "unbind", srv: b.srv, id, title: "Unbind", ok: "Unbind",
			d: `Take back ${r.v} for ${r.who}? The credential stops resolving at once, wherever it is being used. The request that produced it stays approved, because it is history.` };
		u.open("confirm");
	});

	// ---- Confirming ----

	app.bind("over/confirm", () => ({ title: (app.data.confirm || {}).title || "Confirm" }));
	app.bind("over/confirm/d", () => ({ text: (app.data.confirm || {}).d || "" }));
	app.bind("over/confirm/actions/ok", () => ({ label: (app.data.confirm || {}).ok || "OK" }));
	app.on("close", "over/confirm", () => { app.data.confirm = null; });
	app.on("click", "#cf:*", (ev) => {
		const c = app.data.confirm;
		app.data.confirm = null;
		u.close("confirm");
		if (!c || ev.key !== "cf:ok") return;
		const p = u.defproj(c.srv);
		if (c.what === "delete-secret") {
			const name = u.field(`${p}/secrets/${c.id}/name`);
			const err = u.dbxctl(`${p}/secrets/${c.id}/ctl`, "delete");
			if (err) return u.notify("error", `Could not delete ${name}: ${err}`);
			u.notify("success", "Deleted " + name);
			u.poke(`${p}/secrets/ctl`, "refresh");
			u.poke(`${p}/secret-bindings/ctl`, "refresh");
			load(c.srv);
			u.setValue("over/secrets/list", "");
		} else if (c.what === "unbind") {
			const err = u.dbxctl(`${p}/secret-bindings/${c.id}/ctl`, "delete");
			if (err) return u.notify("error", "Could not unbind: " + err);
			u.notify("success", "Unbound");
			u.poke(`${p}/secret-bindings/ctl`, "refresh");
			const b = app.data.bindings;
			if (b) loadBindings(b.srv, b.sec);
			load(c.srv);
		}
	});

	return { openSecrets, reload: () => load() };
};
