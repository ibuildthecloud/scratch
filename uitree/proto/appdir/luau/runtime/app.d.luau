-- app.d.luau: the types of everything an app sees (runtime/init.luau's
-- API). An app is checked against these, strict, every time it loads:
-- code that doesn't check isn't run.

-- A node of the window: what ui.h and ui.with make, and what a slot gets
-- (its template node) and returns.
-- (Declared as extern types so that app code can name them.)
declare extern type UiProps with
	keys: { string }
	map: { [string]: string }
end
declare extern type UiNode with
	type: string
	name: string
	words: { string }
	props: UiProps
	style: { string }
	children: { UiNode }
	slot: string?
end
-- What ui.h and ui.with take: props by name. true/false are on/off,
-- ui.NONE takes a prop away; and
--	style = "words" | { words } | { [word]: boolean }  (add or remove)
--	words = { bare words }  (variants, sizes, flags)
--	controlled = { prop }   widget props the app sets on every render
type UiAttrs = { [string]: any }
type UiChildren = { UiNode }

-- An event of the window (core.md § Events).
declare extern type UiEvent with
	name: string
	key: string
	path: string
	attrs: { [string]: string }
	line: string
	win: string?
	seq: number?
	value: string?
end

-- A value typed into a secret input: it goes into a command and nowhere
-- else. It isn't a string: storing or showing it doesn't type-check.
declare extern type Secret with end

-- A typed key of client state (fs2): persist/… is kept, session/… is
-- lost on restart.
type StateKey<T> = {
	get: () -> T,
	set: (T) -> (),
	clear: () -> (),
	path: string,
}

declare extern type CommandResult with
	state: string
	what: string?
	answer: string?
	error: string?
end
declare extern type DirEntry with
	name: string
	dir: boolean
end
type FileStat = { dir: boolean, size: number, mtime: number }

declare state: {
	-- key(path, default): the value at path, typed by default (what
	-- get gives while nothing is stored).
	key: <T>(path: string, default: T) -> StateKey<T>,
	-- list(path): the names stored under path.
	list: (path: string) -> { string },
}

declare ui: {
	h: (type: string, name: string | number, props: UiAttrs?, children: UiChildren?) -> UiNode,
	with: (base: UiNode, props: UiAttrs?, children: UiChildren?) -> UiNode,
	set: (node: UiNode, rel: string, props: UiAttrs?, children: UiChildren?) -> UiNode,
	find: (node: UiNode, rel: string) -> UiNode?,
	NONE: {},
	quote: (v: any) -> string,
	slots: (fills: { [string]: (UiNode) -> UiNode }) -> (),
	on: (events: string, where: string, fn: (UiEvent) -> (), opts: { win: string? }?) -> (),
	open: (name: string) -> (),
	close: (name: string) -> (),
	isOpen: (name: string) -> boolean,
	reset: (path: string) -> (),
	value: (path: string) -> string,
	file: (rel: string) -> string?,
	ctl: (lines: string | { string }) -> (),
	verb: (path: string, verb: string) -> (),
	write: (rel: string, data: string) -> (),
	notify: (kind: string, text: string) -> (),
	secret: (path: string) -> Secret,
	isEmpty: (s: Secret) -> boolean,
	keep: (path: string, prop: string, statePath: string) -> (),
	resource: (decl: { key: string, params: any, node: string?, start: (any) -> (() -> ())? }) -> (),
	pipe: (rw: string, out: string, keys: string) -> () -> (),
}

declare fs: {
	read: (path: string) -> string?,
	field: (path: string) -> string,
	ls: (path: string) -> { DirEntry },
	dirs: (path: string) -> { string },
	isdir: (path: string) -> boolean,
	many: (fns: { () -> any }) -> { any },
	write: (path: string, data: string) -> (boolean, string?),
	mkdir: (path: string) -> boolean,
	stat: (path: string) -> FileStat?,
}

declare function command(ctl: string, line: string, opts: { what: string?, secret: Secret? }?): string
declare function await(id: string): CommandResult
declare function query<T>(key: string, loader: () -> T): T?
declare function invalidate(prefix: string): ()
-- reload(prefix): in a task, load those queries again now, and wait.
declare function reload(prefix: string): ()
declare function queryError(key: string): string?
declare function stream(path: string, fn: (string) -> ()): ()
declare function onLoad(fn: () -> ()): ()
declare function every(ms: number, key: string, fn: () -> ()): ()
declare function soon(key: string, fn: () -> ()): ()
-- sleep(ms): in a handler, loader or resource, wait.
declare function sleep(ms: number): ()
declare function log(...: any): ()
declare function now(): number
declare json: {
	encode: (v: any, pretty: boolean?) -> string,
	decode: (s: string) -> any,
}
declare stats: { [string]: number }
