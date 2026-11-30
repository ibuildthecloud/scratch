// profile.js: the sidebar's profile row, its menu (over/usermenu) and the
// settings dialog. handlers/over/usermenu and handlers/over/settings in
// agentui. The settings are view state (state.settings): the dialog shows
// them, and the profile, the menu, the theme and the terminal follow.

const DEFAULTS = { name: "Darren Shepherd", email: "darren@example.com", theme: "dark", font: "13", notify: "on" };

export default (app, u, more) => {
	app.defaults({ settings: DEFAULTS });
	const s = () => ({ ...DEFAULTS, ...(app.state.settings || {}) });

	app.bind("nav/footer/profile/who/name", () => ({ text: s().name }));
	app.bind("nav/footer/profile/pfp", () => ({ name: s().name }));
	app.bind("over/usermenu/email", () => ({ text: s().email }));
	for (const k of ["name", "email", "theme", "font", "notify"])
		app.bind(`over/settings/f/${k}/in`, () => ({ value: s()[k] }));
	// The theme is outside the tree: $ui/theme/mode.
	app.effect("theme", () => {
		const t = s().theme;
		try { app.write(`${app.ui}/theme/mode`, t + "\n"); } catch (e) { app.log("theme:", e.message); }
	});
	// The terminal's font size.
	app.bind("main/split/left/term", () => ({ style: { [`text-size=${s().font}`]: true } }));

	// A field changed: its tag is set:WHAT. Text is read from the field's
	// value file (an event's attributes are one word).
	app.on("change", "#set:*", (ev) => {
		const k = ev.key.slice(4);
		if (!(k in DEFAULTS)) return;
		const v = (app.read(`${app.win}/${ev.path}/value`) || "").split("\n")[0];
		app.state.settings = { ...s(), [k]: v };
	});
	app.on("click", "#settings:done", () => u.close("settings"));

	app.on("click", "#menu:*", (ev) => {
		u.close("usermenu");
		switch (ev.key) {
		case "menu:settings": return u.open("settings");
		case "menu:secrets": return more.openSecrets();
		case "menu:keys": return u.notify("info", "Keyboard shortcuts: not built yet");
		case "menu:help": return u.notify("info", "Help: not built yet");
		case "menu:logout": return u.notify("warning", "Logged out (not really)");
		}
	});
};
