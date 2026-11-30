-- host.d.luau: the types of luauhost's native calls (host/main.cpp), for
-- checking the runtime (init.luau and its modules). Apps never see host.

type HostEntry = { name: string, dir: boolean, size: number?, mtime: number? }
type HostStat = { dir: boolean, size: number, mtime: number }
type HostEvent = {
	kind: string,
	id: string,
	ok: boolean,
	line: string?,
	err: string?,
	value: any,
}

declare host: {
	args: { string },
	read: (path: string) -> (string?, string?),
	write: (path: string, data: string, how: string?) -> (boolean?, string?),
	append: (path: string, data: string) -> (),
	ctl: (path: string, line: string) -> (string?, string?),
	ls: (path: string, withStat: boolean?) -> ({ HostEntry }?, string?),
	stat: (path: string) -> HostStat?,
	mkdir: (path: string) -> (boolean?, string?),
	remove: (path: string) -> (boolean?, string?),
	async: (id: string, op: string, a: string, b: string?) -> (),
	stream: (id: string, path: string) -> (),
	timer: (id: string, ms: number) -> (),
	pipe: (id: string, rw: string, out: string, keys: string) -> (number?, string?),
	kill: (pid: number) -> (),
	wait: (ms: number?) -> HostEvent?,
	load: (src: string, name: string, env: { [any]: any }?) -> (((...any) -> ...any)?, string?),
	now: () -> number,
	getenv: (name: string) -> string?,
	log: (s: string) -> (),
	check: (root: string, files: { string }, defs: string?) -> { string },
}
