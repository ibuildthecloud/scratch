// debug.js: the debug window, a file tree of the app's whole namespace
// (/: the 9front root, $ui at /mnt/ui, dbx9p at /mnt/discobox). Opening a
// folder lists it. bin/debug in agentui, which ran its own loop: here its
// events are the same loop's (app.on with win: "debug").

export default (app, files) => {
	const W = `${app.ui}/win/debug`;
	let items = [];
	const write = () => app.write(`${W}/t/items`, (items.length ? items.map(files.line).join("\n") : "empty\t-\t(empty)") + "\n");

	app.on("click", "main/bar/debug", () => {
		if (app.isDir(W)) return app.write(`${W}/ctl`, "activate\n");
		app.write(`${app.ui}/ctl`, "window debug title='Disco debug' size=560,760 pos=center\n");
		app.write(`${W}/tree`, "div root  : v-flex size-full bg=background\n"
			+ "  text head  text='The app''s namespace'  : text-xs text-color=muted-foreground px=10 py=6 flex-shrink-0\n"
			+ "  tree t  : flex-1 min-h=0 px=4\n");
		items = files.rows("/", files.listing(app.root + "/"), true);
		write();
		app.write(`${W}/ctl`, "show\n");
	});
	app.on("expand", "t", (ev) => {
		const id = ev.attrs.id;
		if (ev.value !== "on" || !items.some((r) => r.id === id + "/…")) return;
		items = files.merge(items, id, files.rows(id, files.listing(app.root + id), false));
		write();
	}, { win: "debug" });
};
