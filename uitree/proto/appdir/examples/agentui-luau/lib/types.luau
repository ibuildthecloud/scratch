--!strict
-- types: what the app's modules share: dbx9p's data as the loaders make
-- it (lib/data.luau), and the app's state.

-- A sandbox picked in the sidebar.
export type Sel = { server: string, id: string }

-- A sandbox, from its project's index.
export type Row = {
	server: string,
	id: string,
	name: string,
	title: string,
	display: string,
	program: string,
	parent: string,
	created: string,
}

export type Server = { name: string, primary: boolean, project: string? }

-- A port of a sandbox; loc and url are set while it's forwarded here.
export type Port = {
	key: string,
	port: string,
	loc: string,
	protocol: string,
	serviceId: string,
	serviceName: string,
	url: string,
}

-- The picked sandbox's details.
export type SelInfo = {
	gone: boolean,
	dir: string,
	display: string,
	tags: { [string]: string },
	term: { path: string, status: string }?,
	ports: { Port },
}

export type Route = { hosts: string, paths: string, methods: string }

-- A request waiting on you, from a project's inbox.
export type Request = {
	server: string,
	dir: string, -- the project's directory
	key: string, -- its inbox entry: credential-sreq_…
	kind: string,
	v: { [string]: string }, -- its fields
	parts: { string }, -- use, delegate
	routes: { [string]: { Route } },
	add: string,
}

-- A saved secret of a project, as the answer dialog offers it.
export type SavedSecret = { id: string, name: string, typ: string, hosts: { string } }

export type Cert = { isCA: string, selfSigned: string, sha256: string, spki: string, subject: string }

-- What the answer dialog needs beyond the request.
export type AnswerInfo = { secrets: { SavedSecret }, chain: { Cert }, ca: Cert? }

export type SecretRow = {
	id: string,
	name: string,
	typ: string,
	format: string,
	to: string,
	bind: string,
	val: string,
	lim: string,
	made: string,
}

export type BindingRow = { id: string, var: string, how: string, who: string, lapse: string }

-- A file tree row: a source, a folder, a file, or a folder's placeholder.
export type FileRow = { id: string, parent: string, label: string, icon: string?, disabled: boolean? }

export type View = { filter: string, sort: string, group: string, nest: string }
export type Panes = { files: boolean }
export type Settings = { name: string, email: string, theme: string, font: string, notify: string }

return {}
