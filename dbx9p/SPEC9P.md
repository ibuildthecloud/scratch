# SPEC9P: the file tree, from discobox's OpenAPI spec

dbx9p today maps a hand-picked part of the discobox API to files, in code
(`discobox/*.go`). This is the design for mapping **all** of it, by
interpreting discobox's OpenAPI document at run time: REST conventions
decide almost every operation, and an `x-9p` annotation covers what they
can't. There is no code generation.

Status: built. The classifier (`cmd/spec9p`, package `spec9p`) applies
these rules to discobox's three documents and classifies every operation,
and the runtime (package `specfs`, `dbx9p -fs spec`, the default) serves
the result; [As built](#as-built) says where it differs from this design.
[SPEC9P-ops.md](SPEC9P-ops.md) is the classifier's output: every
operation's place in the tree, and the whole tree.

```sh
cd dbx9p
go run ./cmd/spec9p                    # one line per operation, then totals; exit 1 if any is unclassified
go run ./cmd/spec9p -v                 # with each rule, layout and note
go run ./cmd/spec9p -tree              # the tree the server document makes
go run ./cmd/spec9p -layout get-sandbox   # one response's files, in full
go run ./cmd/spec9p -md -v > SPEC9P-ops.md
#   -spec DIR names discobox's api/openapi (default ../third_party/discobox/api/openapi)
#   -overlay FILE replaces the built-in x-9p overlay (spec9p/overlay.yaml)
```

## Coverage

| document | operations | convention | annotated | reached through the server | excluded |
|---|---|---|---|---|---|
| server.yaml | 175 | 123 | 29 | – | 23 |
| sandbox.yaml | 52 | – | – | 38 | 14 |
| sandbox-agent-only.yaml | 14 | – | – | – | 14 |

Every operation a person can call through `discobox admin api serve` is in
the tree: 152 of server.yaml's 175 directly, and through them all 38 that
the server forwards to the sandbox agent. The 37 excluded operations are the
pool agent's channel to the server (23) and the sandbox agent's channel to
its pool (14, counted under both sandbox documents); neither can be called
with a person's token, and see [Exclusions](#exclusions).

## Where the spec comes from

dbx9p stays a separate program for now and talks HTTP to
`discobox admin api serve`, as it does today. For each server it lists, it
needs that server's document:

1. **Fetched from the server**, `GET /v1/servers/NAME/api/openapi.yaml`.
   The server serves its own canonical document at `/openapi.yaml`
   (`server/internal/server/docs.go`), and `api serve` forwards any path
   under `/api/`, so each server's tree is built from the API it actually
   has. Servers are upgraded separately (station76, beenie and discobox
   need not be on one version), so one document for all would be wrong for
   some. Kept per server and re-fetched when the server's `info.version` or
   its connection changes. Verified: `GET /v1/servers/NAME/api/openapi.yaml`
   answers each server's document through `api serve` (station76, beenie
   and discobox, 2026-11-25). Its `info.version` is `0.1.0` on every
   server, so it says nothing; the document is fetched again when the
   server's address or id changes, and servers whose documents are the same
   share one set of routes.
2. **Else an embedded copy** of `server.yaml` (`go:embed`, refreshed from
   `../third_party/discobox` by a `go generate` step), for a server that
   doesn't answer it. The tree then says so in that server's `sync` file.
3. **`-spec FILE`** replaces both, for development.

Only `server.yaml` is needed at run time. `sandbox.yaml` is generated from
it (`api/internal/gensandboxopenapi`: the `x-sandbox-agent` operations, with
`agent/` taken out of their paths, plus `sandbox-agent-only.yaml`), and the
tree reaches the sandbox through the server's forwarding operations; the
classifier reads the sandbox documents only to prove that every operation in
them is covered.

The x-9p annotations live in `spec9p/overlay.yaml`, embedded in dbx9p and
keyed by `operationId`, until discobox's `server.yaml` carries them. An
`x-9p` in the document wins over the overlay's entry. At run time an overlay
entry for an operation an older server lacks is ignored; the classifier,
run against the reference checkout, fails on one.

The interpreter (`spec9p`) imports only `gopkg.in/yaml.v3` (which discobox
already uses), so it can move into discobox unchanged.

## The tree

```
ctl  events  sync
servers/NAME/            one per server api serve lists (GET /v1/servers): address id primary
  ctl events json sync
  peers/ projects/ providers/ server/ ssh/       the server's own tree, from its document
```

`servers/` is the one level not in any document: it is `api serve`'s, and
stays hand-written. Below `servers/NAME/` everything comes from that
server's document, at the path the operation has, with `{param}` segments
becoming one entry per element. Abridged (the full tree is at the end of
[SPEC9P-ops.md](SPEC9P-ops.md#the-tree)):

```
servers/NAME/projects/PID/                     name default sandboxUpgradePolicy …   ctl: delete
  sandbox-events                               the raw SSE stream (live source for sandboxes/)
  audit/dns  audit/http                        logs: one JSON record per line
  secret-binding-events  secret-refreshes      logs
  bound-secrets                                query file (targetKind= target=)
  pools/POOL/  harness-configs/HC/  secrets/S/  secret-bindings/B/  gateways/NAME/ …
  adoption-requests/R/  trust-requests/R/  secret-requests/R/ …      ctl: approve deny
  sandboxes/SID/                               the Sandbox's fields   ctl: start stop suspend restart …
    live/                                      SandboxEventData from sandbox-events: displayState …
    meta/                                      name description tags (writable)
    config/  runtime/  pool/  harnessConfig/ … nested objects
    exec-events  harness-hooks                 logs
    execs/EID/                                 the exec's fields      ctl: start delete
      attach                                   the terminal: read output, write input (execstream codec)
      input                                    write-only: typed into the terminal
      run  wait                                query files
      logs                                     the exec's output, as bytes
      lifecycle                                log
      screen/  resources/                      cols rows lines …; data sampledAt, history, stream
    services/SVC/ tools/T/ host-trusts/T/ harness-config-changes/
    sources/SLUG/                              listed from config (hand-written)   ctl: pull
    files/…                                    the sandbox's own files
```

### Files every directory has

| name | what |
|---|---|
| `ctl` | write one command per line (below); read for the verbs it takes, or, after a write on the same open, that command's answer |
| `events` | as today: `new/update/delete PATH k=v… seq=N`, covering everything below, generated by diffing |
| `json` | the node's last fetched value, whole, as the API sent it |
| `sync` | where the node's data comes from and how fresh it is: `source=sandbox-events state=live at=…`, `poll=2m listed=…`, `error=…` (replaces today's `stream`, `listed`, `status` and `error` fields) |

A field the API calls one of these names is served as `NAME_` (none does
today; the classifier checks).

## The conventions

Applied in this order to each operation; the classifier's rule names match.
"Node" is a directory the tree holds, "field" a file of a node.

**Paths**

1. **A path is directories.** Static segments are names; a `{param}` segment
   is one entry per element. `projects/{projectId}/sandboxes/{sandboxId}`
   is `projects/PID/sandboxes/SID/`.
2. **The agent prefix goes.** An operation marked `x-sandbox-agent` loses the
   `agent/` after `sandboxes/{sandboxId}/`, exactly as `gensandboxopenapi`
   takes it off for sandbox.yaml, so `…/agent/execs` is `sandboxes/SID/execs/`
   (as in today's dbx9p) and both documents name one place. The classifier
   checks nothing then clashes.
3. **Entries without a listing.** A `{param}` with no listing above it gets
   its entries from the parent's field of that name if it has one, else it
   is *walk-only*: walking to a name fetches it, and the directory lists
   what has been walked to (`pools/POOL/audit/http/EXCHANGE` from an id in
   `audit/http`), unless `from` names a listing (`sandboxes/SID/sources/`,
   listed from the sandbox's config).

**Reads**

4. **A listing is a directory.** A GET whose answer is an array of objects,
   or an object whose one array of objects is the items (`{"sandboxes":
   [...]}`), lists a directory. Its entries are named by a key field: the
   item path's parameter names it (`{sandboxId}` → `id`, `{gatewayName}` →
   `name`, `{slug}` → `slug`), else the first of `id name slug key digest`
   the element has. The wrapper's scalars (`observedAt`) are files of the
   directory. Without an item GET, the element itself is the entry's
   fields. Optional filters (`?tag=`) aren't used: the directory is the
   whole listing (see query files).
5. **A paged listing is a log.** A listing with `limit`, `after`, `since`,
   `until`, `cursor` or `before` is time-ordered history that is never read
   whole, so it is one file of JSON lines, newest last, not a directory.
   Reading it gives the default page; writing `since=… limit=…` first (on
   the same open) filters it, and the tree follows `after` while the answer
   says there is more. Other wrapper fields (`unavailablePools`) come last
   as `# NAME=JSON`. (`audit/http`, `exec-events`, `harness-hooks`,
   `secret-refreshes`.)
6. **An item or singleton is a directory of fields.** An item GET
   (`…/{param}`) fills its entry; a GET of a static path (`/server`,
   `…/screen`) is a directory of its own. A value is laid out by its schema:

   | schema | file |
   |---|---|
   | string, number, integer, boolean | a file: the value and a newline; absent or null is an empty file, so every element has the same files |
   | enum | as its scalar |
   | array of scalars | lines |
   | map of scalars (`additionalProperties`) | `key=value` lines, sorted (as `tags` today) |
   | object | a directory of its fields |
   | array of objects | a directory, entries named by their key field, else `0 1 2 …` |
   | map of objects | a directory, one entry per key |
   | `oneOf`/`anyOf` | the fields of every variant; the discriminator, when there is one, is a field |
   | `allOf` | the merged object |
   | free-form, recursive, or more than 4 objects deep | a file holding JSON |
   | `format: binary` | the bytes |

   `$schema` (Huma's link to the body's schema) is not data and is left
   out. A field whose name a path also uses merges with it (the path's
   operations serve it: `Project.sandboxes` is `sandboxes/`). A field
   holding elements of a collection listed elsewhere (`Project.harnessConfigs`,
   `Sandbox.execs`) is left to `json`: the collection is where they are.
7. **A GET that needs arguments is a query file.** Required query parameters
   (`bound-secrets?targetKind=…`) make a file you open read-write, write
   `k=v…` to, and read the answer from, like Plan 9's `/net/cs`. The answer
   is the JSON, or, for a non-JSON body, the bytes.
8. **Other content.** A non-JSON GET (`application/octet-stream`,
   `application/x-tar`, `text/plain`) is a read-only file of its bytes. A
   `text/event-stream` GET is a stream file: each open is a connection,
   reads block for the next event, its SSE text as sent. A websocket (`101`)
   needs a codec, so it is annotated (`stream`).

**Writes.** Every write is one request, and its refusal is that write's
error.

9. **A POST to a collection is `ctl new`.** `echo new name=x >sandboxes/ctl`.
   Open `ctl` read-write and read after writing to get the new entry's name
   (and its JSON), like `/net/tcp/clone`.
10. **`POST …/VERB` is a ctl verb on the parent.** `start`, `approve`,
    `refresh-image`, `clear-cache`. A parent with no GET (`files/`,
    `harness-config-changes/` has one; `autostop/` doesn't) is a plain
    directory holding `ctl`. A verb's answer, when it has one, is read back
    from `ctl` the same way.
11. **PATCH makes fields writable.** The request's fields become writable
    files of the node: writing `name` sends `{"name": …}`. A field the GET
    doesn't have (`meta/setTags`, `removeTags`) is a write-only file. Writing
    `json` sends a whole patch. `PATCH …/meta`, with no GET of its own,
    writes the parent's `meta/` fields; `meta/ctl tag k=v…` and
    `untag k…` (annotation `verbs`) fill its `setTags`/`removeTags`.
12. **PUT.** On an item, `ctl put k=v…` sends them as the PUT body (a PUT
    that only applies the fields given, `update-secret`, is annotated
    `merge` and mapped as a PATCH instead); where
    the collection has no POST (gateways are created by PUT), `ctl new KEY
    k=v…` on the collection PUTs a new one. `PUT …/FLAG` and `DELETE …/FLAG`
    with no body are a flag: if the parent has a boolean field of that name
    (`Project.default`), that file is writable (`true` PUTs, `false`
    DELETEs, refused when there's no DELETE); else `ctl FLAG on|off`.
13. **DELETE of an item is `ctl delete`.** Never `Tremove`: the tree refuses
    `rm` (an agent's `rm -rf` over the mount once did nothing because of
    this). The one exception is the `files/` mirror, where `rm` removes the
    sandbox's file, as it would inside the sandbox.
14. **Every write is also a ctl verb.** Whatever form an operation takes,
    its node's `ctl` also takes it by its last path segment, with the same
    arguments; a write-only file or a query file is a convenience over it.

**Out**

15. **Machine-to-machine operations are excluded.** An operation that
    declares its own `Authorization` header authenticates as something
    other than the person: the pool agent's signed assertion, a worker's
    `secret:resolve` assertion. `api serve` replaces that header with the
    person's token, so the server refuses it; and what most of them say (a
    pool's state report, a resolved secret) isn't a person's to say. This
    is all of `/pool-agent/…`.
16. **An operation another document's operation reaches is that one.**
    sandbox.yaml's `GET /api/projects/{p}/sandboxes/{s}/execs` is the
    server's `list-sandbox-execs`: the same place in the tree, reached
    through the server.

### Arguments

A ctl line, a query file's write and a `new` are `VERB k=v k=v…`, quoted as
rc and uitree's ctl quote (`'…'`, `''` for a quote), from the request body's
schema and the query parameters:

| schema | argument |
|---|---|
| scalar | `name=value` (`true`/`false`, numbers as written) |
| array of scalars | `name=a name=b` |
| map of scalars | `name.KEY=value` (`setTags.env=prod`) |
| nested object | `parent.child=value`, two levels deep |
| anything else | `name=JSON` (a value starting `{` or `[` is JSON) |
| the whole body | `VERB {…}`: one JSON object instead of `k=v`s |

A missing required argument, an unknown one or a bad value is refused by
the tree before any request, with the verb's usage. Reading a fresh `ctl`
lists every verb with its arguments, e.g.
`start force=boolean`, `new name!=string peerId!=string`. ([SPEC9P-ops.md](SPEC9P-ops.md)
lists each operation's.)

### Errors

A refusal is RFC 9457 `application/problem+json` (or, from the agent,
`ErrorResponse`). It fails the write, read or open that caused it with
`title: detail` as the 9P error. Linux's v9fs hides that text
(`Unknown error 526`), so the tree also keeps it: reading `ctl` back on the
same open gives the last line's error, and the node's `sync` has the last
fetch error. A failed fetch is an `error PATH msg=…` event, as today. An
`ErrorResponse`'s `error` field is its text.

### What changed from the draft

- **`ctl new` reads back.** Creates return the new entry's name on a read of
  the same open (`/net/tcp/clone`), since a create you can't find again is
  half a create; any verb's answer can be read back the same way.
- **Paged listings are logs, not directories** (audit, events, hooks,
  refreshes): they are history, unbounded, and queried by time.
- **GETs with required parameters are query files**, and so are POSTs
  whose answer is the point (`wait`, `run`), by annotation (`rpc`).
- **Maps of scalars are `key=value` lines** in one file, as `tags` is
  today, not a directory of files; a map of objects is still a directory.
- **`lazy` is gone as a key: laziness is the default** (see below). `poll`
  stays for the few things kept current without a stream.
- **`live` is on the stream** and says which collection it keeps current,
  how SSE event types map to new/update/delete/reset, and which
  subdirectory its data fills (`into`): the stream's data isn't the
  listing's schema.
- **New keys:** `rpc`, `write`, `log`, `guard`, `from`, `note`.
- **Exclusion by convention** for operations with their own
  `Authorization` header, instead of 23 `exclude` annotations.
- **`agent/` is dropped** for forwarded operations (as discobox's own
  generator does), and fields that duplicate a listed collection are left
  to `json`.
- **Field names are the API's** (`displayState`, not `display`)
  everywhere; nothing is renamed unless a convention requires it (none does
  today), so dbx9p's short names go.

## x-9p

`x-9p` is an object on an operation. Each key is optional.

| key | type | meaning | example |
|---|---|---|---|
| `exclude` | string | Not in the tree; the value says why. | `exclude: agent-only; the server's copy is sandboxes/SID/runtime/agentStatus` |
| `name` | string | The file, directory or verb's name, instead of the path segment. | `name: lifecycle` (`execs/EID/events` would be the reserved `events`) |
| `key` | string | What names a listing's entries: a field, or a template of `{field}`, `{a.b}`, and `{(f).x}` for the field `x` of the object named by `f`'s value. | `key: "{kind}-{(kind).id}"` → `trust-R123` |
| `live` | object | This event stream keeps a collection current. `collection` (path from the stream's node), `data` (the event data's schema), `key` (data field naming the element), `kinds` (SSE event type → `new`/`update`/`delete`/`reset`), `cursor` (query parameter for the last id; `Last-Event-ID` is always sent), `complete` (how replay ends), `fields: whole\|partial`, `into` (the element's subdirectory the data fills). | see `stream-sandbox-events` below |
| `poll` | duration | Fetch this often while anyone has an `events` file open on it or below; `always 2m` to poll unwatched. | `poll: 2m` |
| `stream` | `sse`, `execstream`, `bytes` | The codec of a streaming response. A codec can add ctl verbs to the open stream (`execstream`: `resize COLS ROWS`). | `stream: execstream` |
| `rpc` | bool | A query file instead of a ctl verb: write the arguments, read the answer. | `rpc: true` on `wait-sandbox-exec` |
| `write` | string | A write-only file; each write is one request, its bytes the named body field (`[]` for an array of one). | `write: "input[].text"` |
| `log` | `lines` or a field | A log file instead of a directory, though not paged: `lines` is JSON lines; a field name is that field of each element, decoded (base64 for `format: byte`) and concatenated. | `log: data` → an exec's output |
| `tree` | object | One role in a path-addressed API served as a mirrored tree: `root` (the directory), `role` (`list stat read write mkdir remove move copy wstat tar-out tar-in`), `param` (the query parameter or body field holding the path). | `tree: {root: files, role: read, param: path}` |
| `effect` | list | What it does beyond what it says: `wakes` (starts a stopped sandbox), `relaunches` (an ended terminal), `slow` (large or costly). | `effect: [wakes, relaunches]` |
| `guard` | string | `FILE=V[,V]` relative to the operation's node, `; `-joined, read fresh before the operation runs. On an item GET, the guard of every `wakes` operation below. | `guard: live/displayState=running` |
| `from` | string | Where a `{param}`'s entries come from when nothing lists them: a parent field, `walk`, or `hand-written: …` for a listing dbx9p computes. | `from: "hand-written: config.source.slug and each config.sourceCodeReferences[*].slug"` |
| `verbs` | map | Extra ctl verbs that each fill one body field of the operation. | `verbs: {tag: setTags, untag: removeTags}` |
| `merge` | bool | A PUT that applies only the fields given: mapped as a PATCH (writable fields), not `ctl put`. | `merge: true` on `update-secret` |
| `query` | map | Query parameters a listing is always fetched with: a standing filter, so the directory is only that part of the collection. | `query: {status: pending}` on `list-approval-requests` |
| `note` | string | Said in the report. | |

The overlay (`spec9p/overlay.yaml`) annotates 29 operations, and excludes
the 14 agent-only ones with their reasons:

```yaml
stream-sandbox-events:
  name: sandbox-events
  stream: sse
  live:
    collection: sandboxes
    data: SandboxEventData
    key: sandboxId
    kinds: {sandbox.created: new, sandbox.updated: update, sandbox.deleted: delete, reset: reset}
    cursor: lastEventId
    complete: an event with only an id ends the replay of current state
    fields: whole
    into: live
list-sandboxes:     {poll: 2m, effect: [slow]}
get-sandbox:        {guard: live/displayState=running}
attach-sandbox-exec: {stream: execstream, effect: [wakes, relaunches], guard: status=running}   # read-write: output and input
attach-sandbox-exec-once: {name: run, rpc: true, effect: [wakes]}
send-sandbox-exec-input:  {write: "input[].text"}
wait-sandbox-exec:  {rpc: true}
list-sandbox-exec-logs:   {log: data, effect: [wakes]}     # and list-sandbox-service-logs
list-sandbox-exec-events: {name: lifecycle, effect: [wakes]}
get-sandbox-exec-resources, list-sandbox-exec-resource-history: {effect: [wakes]}
stream-sandbox-exec-resources: {stream: sse, effect: [wakes]}
update-sandbox-meta: {verbs: {tag: setTags, untag: removeTags}}
update-secret:      {merge: true}
pull-sandbox-source: {from: "hand-written: config.source.slug and each config.sourceCodeReferences[*].slug"}
list-approval-requests:  {key: "{kind}-{(kind).id}", query: {status: pending}, poll: 15s}   # the inbox: pending only
list-secret-rejections:  {key: "{secretId}-{sandboxId}-{host}"}
list-sandbox-files … import-sandbox-files: {tree: {root: files, role: …}}   # 11 operations; the reads also effect: [wakes]
```

## Live state

The tree holds a copy of what it has fetched, and **every event comes from
comparing** a fetch with that copy (`tree.Update`), however coarse the
source: a stream sending a sandbox's whole state, a listing of 160
sandboxes, a GET. Only fields that changed become `update` events; an entry
a complete listing no longer has is `delete`. This is what dbx9p does now,
generalized: each node's fields have one source.

Sources, from cheapest:

- **Lazy (the default).** A listing is fetched when its directory is read
  or walked into, an item's GET when one of its files is opened, and kept
  for a few seconds (default 5s) so that `ls; cat` doesn't refetch. An item
  is filled from the listing first; its GET is fetched only if its schema
  has fields the listing's element lacks. Nothing is fetched for a
  directory nobody looks at.
- **Watched.** While an `events` file is open on a node or above it, the
  listings and items under it that have been read are refetched every
  `poll` (default 30s; a running sandbox's `execs/` as today), so events
  flow without a stream. Closing the last `events` stops it.
- **Polled always** (`poll: always DURATION`), for a node the tree wants
  current regardless (none needs it today).
- **Live** (`live`). A stream that keeps a collection current: its
  `new`/`delete` decide which entries exist (as the sandbox stream does
  now), and its data fills `into` (`sandboxes/SID/live/`). Replay on a
  fresh connection, or after `reset`, ends at `complete`; entries it
  didn't send by then are removed, and the collection is relisted. The
  cursor is kept and sent on reconnect (backoff 1s to 30s). A listing of
  that collection then only fills fields of entries the stream has sent,
  and is polled slowly (`list-sandboxes: poll: 2m`, because it is ~5 MB).
  The project-level live stream (`sandbox-events`) is always loaded: it
  runs for every project from the start, as now, since the project list is
  cheap and sandboxes are what everything watches. Every other subtree
  loads lazily.

So a whole-tree `events` reader sees changes to everything that has been
loaded (read, walked into, or watched) plus everything a live stream feeds,
which today is every sandbox's membership and `live/` state in every
project. A subtree nobody has looked at produces no events until it is
read.

**Eviction.** What was fetched is a cache, not a copy of the server: a
fetched subtree that nobody has read, walked into or watched for a while
(default 5 minutes, `-evict` to change) is dropped, and the next read
fetches it again. Dropping it sends no events (the data is no longer
known, not deleted); an `events` reader that cares about it keeps it
watched, so it isn't dropped. Never dropped: anything a live stream feeds
(sandbox membership and `live/`), the servers and projects above it, a
node with an open file (an `attach`, a log or query file being read), and
a node a hand-written view depends on while that view is open. So memory
follows what is in use, plus the live collections, however long dbx9p
runs.

**File contents aren't cached.** Under `files/`, every read of a file is a
read through to the API (`files/content`, with the read's offset and
count where the API takes a range, else the whole file per open, kept only
for that open), and every write goes straight through. Listings and stats
under `files/` follow the lazy rule above (a few seconds, then refetched),
and nothing under `files/` is watched or polled: a directory there is as
current as its last read. Content changes under you, and it can be large,
so a cached copy would be stale or expensive or both.

`ctl refresh` (every node) refetches that node and everything below that has
been fetched, skipping anything with `effect`. `sync` says which source each
node has and how it stands (`state=connecting|live|down`, `listed=TIME`,
`error=…`).

## Effects and safety

The rules that keep reading the tree from changing anything:

1. **Walking, listing, `stat` and `ls -l` never call an operation with an
   effect**, and never anything but GETs.
2. **A GET with `effect: [wakes]` is guarded.** Opening it is refused unless
   the guard of the nearest item above it holds, read fresh
   (`get-sandbox`'s `live/displayState=running`), with an error saying how
   to start it (`echo start >ctl`). Which forwarded operations start a
   stopped sandbox is the server's route table
   (`server/internal/server/sandbox_agent_terminals_proxy.go`): its *read*
   and *action* uses start one, *inspect* and *observe* don't (they answer
   from the last inventory). The overlay copies the reads' `wakes` from it.
   Upstream, an `x-sandbox-use: action|read|inspect|observe` on each
   forwarded operation would make this a convention.
3. **`relaunches`** (attach to an ended harness terminal relaunches it): the
   operation's own guard (`status=running`) is also checked, and an ended
   attach is never reopened, as today.
4. **Writes are explicit and unguarded.** A ctl verb, a field write or a
   `files/` write into a stopped sandbox is an *action*: it starts it. That
   is what the person asked for (`ctl start`, `ctl restart` on a service).
   `reprovision` is an *inspect*: refused when the sandbox isn't running.
5. **Nothing is retried that isn't a GET.** A refused write is the error;
   the tree doesn't resend.
6. **`slow`** operations are never fetched by `refresh` of a node above
   them, only when their own directory is read or polled.
7. **Arguments aren't logged or echoed.** A ctl line can carry a secret
   (`secrets/S/ctl refresh value=…`, `sources/SLUG/ctl pull password=…`);
   events carry only fetched state, and no GET a person can call returns a
   secret value.
8. **`attach` is one terminal per open.** An open is one websocket attach;
   reading gives its output (the screen dump first), writing sends input
   frames on the same attach. Opening it read-only never sends input, as
   dbx9p does now. `input` stays as its own write-only file (the `/input`
   operation, which types without attaching).
9. **No `Tremove`** except in the `files/` mirror (rule 13 above).
10. **Auth:** the socket is the only access control, as today (mode 0600,
    no `tcp!` until attach authenticates).

## Multi-server

`servers/NAME/` is one per server `GET /v1/servers` lists, re-read every 15s
as now. Each has its own document (fetched, above), its own classifier run
(the routes are built when its document arrives, cheaply: it is a pure
function of the document and the overlay), its own live streams and sync
workers, and its requests go to `/v1/servers/NAME/api` + the operation's
path. A server whose document can't be had is listed with its `sync` saying
why and nothing below it. Version skew is per server: an operation an older
server doesn't have is simply not in its tree.

## The sandbox agent's documents

- **sandbox.yaml** (52 operations) is generated from server.yaml: the 38
  `x-sandbox-agent` operations the server forwards to the agent, plus the 14
  of sandbox-agent-only.yaml. The 38 are in the tree through the server
  (`/projects/{p}/sandboxes/{s}/agent/…`, served at
  `sandboxes/SID/…` without the `agent/`). The classifier matches each to
  its server operation and reports it as reached through it.
- **sandbox-agent-only.yaml** (14) is what the agent serves its pool alone:
  the server has no route to any of it, several need pool-only token scopes,
  and each is either the pool's own machinery (runtime config, autostop
  handshake, cache clear, capture/ack) or a copy of something the server
  already serves the person (agent status → `runtime/agentStatus`,
  inventory → `execs/ services/ tools/` while stopped, meta → `meta/`).
  All 14 are excluded, each with its reason in the overlay.
- **`files/`** (11 operations, `tree`): the sandbox's own files as a
  directory tree, rooted where the API roots a relative path: its `path` is
  "absolute, or relative to the default user's home; a leading `~` is that
  home", so `files/` is the sandbox user's home and a walk below it is a
  relative path (`files/src/x` → `path=src/x`). Absolute paths outside the
  home (`/workspace`, `/etc`) aren't reachable through the mirror; there is
  no second root (open item below). 9P maps directly: walk + `stat` →
  `stat`, read a directory → `list`, `read` (offset and count become
  `offset`/`length`), write a file → buffered and sent as one `write`
  (`PUT content`) on close, with `ifVersion` from the open's `stat` so a
  concurrent change fails the close instead of being overwritten; `create`
  → `mkdir` or an empty `write`; `remove` → `remove` (the only place the
  tree takes `rm`); `wstat` name → `move` (9P2000 renames only within a
  directory; elsewhere `files/ctl move from= to=`), `wstat` mode/mtime →
  `metadata`; `files/ctl copy from= to=`. `tar-out` and `tar-in` are a
  query file beside the mirror, `sandboxes/SID/archive` (a name inside
  `files/` could shadow a real file): write `path=…`, then read a tar, or
  write a tar, which is sent on close. Reads are guarded (they start a
  stopped sandbox); writes aren't.

## What stays hand-written

| dbx9p today | in the generic tree | |
|---|---|---|
| `servers/NAME/` (`address id primary status error`) | the same, plus `sync` | hand-written: not in any document |
| `projects/PID/index` (TSV for uitree `list`) | a computed view | hand-written override: a view over `sandboxes/*/` with columns from `live/` and `meta/`. Kept, perhaps generalized to `index` on any collection with `x-9p: {index: [fields…]}` later |
| sandbox fields `name title display state desired runtime program blocked app error powerdown tags parent creator at created` | `live/displayState live/state live/desiredState …`, `meta/name`, `displayName`, `createdAt`, `meta/tags` | generic, with the API's names; the short names go, and the example app moves to the API's |
| (none) | `sandboxes/SID/sources/` | hand-written listing: the slugs in the sandbox's `config.source` and `config.sourceCodeReferences`, so `sources/SLUG/ctl pull` can be found (`from` on `pull-sandbox-source`) |
| `stream` `listed` on a project | `sync` | generic |
| sandbox `ctl start|stop|suspend|restart [force]; unarchive; repair; reconcile` | the same verbs, plus `purge release upgrade reprovision complete-source-push harness-secrets secret-bindings delete`, with `force=true` instead of a bare `force` | generic |
| `execs/EID/tty` (output only) | `execs/EID/attach`, read-write: output and input on one attach (`tty` is a field of SandboxExec: whether it has one) | generic, `stream: execstream`; dbx9p's guard rules become `guard` and `relaunches` |
| `execs/EID/ctl resize COLS ROWS` | a verb the `execstream` codec adds while an `attach` is open | codec code, hand-written once |
| `execs/EID/size` (polled every 2s while `tty` is open) | `screen/cols`, `screen/rows`; the codec polls `screen` while an attach is open | codec code |
| execs `primary terminal harness command …` | the SandboxExec's own fields | generic |

## Code

- **`spec9p/`** (this work): `Load` reads a document into plain maps
  (`$ref` followed, `allOf` merged, `oneOf`/`anyOf` folded, nullable and 3.1
  type lists handled); `Classify` turns every operation into a `Route`:
  class, form, directory, file or verb, arguments, entry key, file layout,
  annotation. The runtime's router is the same `Route`s, indexed by tree
  path template: a walk matches a template, a read or write finds the
  route, and the route says which request to make.
- **What `tree/` needs** for the runtime: writable field files (today only
  `ctl`, `SetGen` and `SetStream`), query files (state per open), a
  directory whose children are fetched on walk or read, `Tcreate`/`Tremove`
  for a `tree` mirror only, and a ctl read-back. `p9/` needs nothing.
- **`discobox/`** keeps only `servers/`, `index` and the `execstream`
  codec; the rest of `sync.go`/`execs.go` is replaced by the router.

## Upstream: `discobox admin api serve --9p`

Later, the same packages move into discobox (`p9/`, `tree/`, `spec9p/` to
`pkg/`), and `api serve` serves 9P beside HTTP on a second private socket
(reusing `listenForAPI`'s checks). The changes then are small: the document
is `openapi.ServerYAML` for the primary and still fetched for remote
servers (which may be other versions); requests call the server set's
per-server client directly rather than looping back over HTTP; the overlay
becomes `x-9p` in `server.yaml`.

**`x-sandbox-use`.** discobox will put each forwarded operation's use
(`action`, `read`, `inspect`, `observe`) on it in `server.yaml`, from the
route table in `sandbox_agent_terminals_proxy.go` (which could then be built
from the spec). A convention replaces the hand-copied `effect: [wakes]`
list: a GET whose use is `read` or `action` wakes, and is guarded. This can
be done before the move; the overlay's `wakes` entries are deleted then. Nothing in the design depends on being inside discobox.

## Exclusions

All 37 are "can't": nothing reachable as a person can call them.

- **server.yaml, 23, all of `/pool-agent/{poolId}/…`** (convention 15):
  `get-pool-asset-blob resolve-pool-asset get-pool-asset-manifest
  resolve-driver-key resolve-gateway-headers resolve-sandbox-raw-secret
  resolve-sandbox-secret report-pool-resources report-sandbox-agent-status
  mint-sandbox-agent-status-tokens create-sandbox-credential-request
  get-sandbox-credential-request list-sandbox-credentials
  list-pool-host-trusts report-sandbox-inventories
  report-sandbox-secret-rejection authorize-pool-sandbox-start
  report-pool-sandbox-states complete-pool-sandbox-suspend
  create-sandbox-trust-request get-sandbox-trust-request
  list-pool-held-sandboxes update-pool-status`. Each takes a pool agent's
  signed assertion or a worker's `secret:resolve` assertion; `api serve`
  sends the person's token instead. Even if it could pass one, its writes
  are a pool's reports (forging them corrupts the server's view of the
  pool) and its reads resolve raw secrets for a sandbox. What a person
  wants from them is already in the tree: pool state in `pools/POOL/`,
  credential and trust requests in `secret-requests/` and
  `trust-requests/`, host trusts in `sandboxes/SID/host-trusts/`.
- **sandbox-agent-only.yaml, 14** (and the same 14 in sandbox.yaml): the
  agent serves them to its pool only; see above, and each reason in
  `spec9p/overlay.yaml`.

## As built

The runtime (`specfs/`) follows the design above, with these differences
and details the design left open:

- **Data is laid out when it is looked at.** A node's own fields are
  files as soon as it is fetched, but a directory of data inside it
  (`config/`, `runtime/`, `harnessConfig/`) is an empty directory until
  something walks into it, lists it or opens a file in it; it is laid out
  then from the node's JSON, and from then on each fetch updates it, with
  events. This is "a subtree nobody has looked at produces no events" at a
  finer grain, and it is what keeps memory near the old server's: a full
  listing of 155 sandboxes is ~150,000 JSON values, which as files took
  ~100 MB RSS; laid out lazily dbx9p is 40–60 MB serving agentui (the
  hand-written tree was ~20 MB). A static directory that a
  field fills (`meta/`) is always laid out.
- **A slow listing is reused for its poll interval**, not 5s: an `ls` or
  `index` read doesn't fetch `list-sandboxes` (4–5 MB) again within 2m.
  `ls sandboxes/` doesn't fetch it at all (the stream says which entries
  there are); `index`, which needs titles, does. An entry a listing fills
  is refreshed, after 5s, by listing its collection again (one request for
  `for(e in execs/*) cat $e/status`), unless that listing is slow; then by
  its own GET.
- **`index`** columns: `id`, `live/name`, the title (`meta/name`, else
  `displayName`, else the name), `live/displayState`,
  `live/program/state`, `live/parentSandboxId`, `createdAt` (else
  `live/at`), UTC; newest first.
- **`servers/NAME/`** holds `GET /v1/servers`' fields by its names:
  `address id primary registered` (`true`/`false`, as every boolean
  file).
- **Verbs by convention 14:** a PATCH is also `ctl patch k=v…` (and a
  write of `json`), a flag `ctl NAME on|off`, a query or write file
  `ctl NAME k=v…`. `ctl` lines are applied as they are written; a refusal
  fails that write and reads back as `error: TITLE: DETAIL`. The answer
  reads back at 0 (pread) or, the first read after a write being at the
  offset the write left the open at, from there: rc's
  `{echo verb >[1=0]; cat} <>ctl` reads it.
- **`approval-requests/` is the inbox** (x-9p `query: {status: pending}`):
  only what waits on a person, polled every 15s while watched, so a client
  following `events` sees a request arrive and go. Unfiltered it is every
  request the project ever had (1,300 on station76's); each kind's history
  is its own collection (`secret-requests/`, `trust-requests/`, …).
- **`files/`:** walking to it calls nothing (the home is a directory);
  listing it, walking further or reading are guarded. A refusal past the
  first name of a multi-name walk reaches a 9P client as "does not exist"
  (a partial walk carries no error); listing `files/` itself gives the
  guard's text. `files/ctl move|copy` isn't served (a `ctl` there would
  hide a file called `ctl` in the home); rename within a directory is
  `wstat`. Stats and listings are reused 5s; contents never.
- **Eviction** keeps a live collection's entries and their `live/`, and
  every static directory (`execs/`, `meta/`, `sources/`); the data in them
  goes. A `json` of an entry a listing filled is fetched by its GET when
  read, so a listing's JSON isn't kept twice.
- **Watched means at or above.** An app that reads the root `events` (as
  agentui's `watch` does) watches everything: nothing it has read is
  evicted, and everything it has read is polled (every 30s; the sandbox
  listing every 2m; an exec's `screen/` every 2s while attached). Reading
  a narrower `events` keeps less.
- **`ports/`** (x-9p `ports: runtime.agentStatus.ports` on
  `get-sandbox`) is a hand-written view under each sandbox, like
  `sources/`: one directory per reported port (`PORT`, `PORT-udp`) with
  the report's fields, the `host` a tunnel dials, and `local`/`url` while
  forwarded. `ports/ctl forward|unforward` is sandbox-wide rather than per
  port: a forward follows the sandbox's ports as they come and go, which
  per-port verbs would leave to the client. A forward is a loopback
  listener per TCP port and, per connection, a websocket to
  `…/sandboxes/SID/agent/tcp/attach?host=H&port=N` (not in server.yaml; `api
  serve` forwards it; the CLI's `/api/projects/…/tcp/attach` is the
  server's legacy alias for it), carrying execstream frames: Input and CloseInput
  out, Stdout, CloseOutput and Error back, so each direction's end is a
  TCP half close. While forwarded the sandbox is read every 5s
  (`PortPoll`) while running and held from eviction; the listeners exist
  only while `live/displayState` is `running`, so a connection never
  starts it. UDP (`/udp/attach`, a datagram per frame) isn't forwarded.
- **Not built:** `poll: always` (nothing uses it), `files/ctl`, a second
  root for absolute paths (open item 1).

## Decisions

The open questions of the first draft, as decided:

1. **Field names** are the API's everywhere; no remapping unless a
   convention requires it (none does now).
2. **The sandbox stream's state** stays in its own `sandboxes/SID/live/`.
3. **`rm`** (Tremove) is allowed inside the `files/` mirror, and only there.
4. **`files/` is rooted where the API roots a relative path**, the sandbox
   user's home.
5. **Terminal input:** `attach` opened read-write is one attach, reads
   output and writes input; `input` stays as its own file.
6. **Keys:** `secret-rejections` by `{secretId}-{sandboxId}-{host}`;
   `approval-requests` stays, keyed `{kind}-{(kind).id}`.
7. **Sources** get a hand-written listing from the sandbox's `config`.
8. **Verb names** are the API's (`secret-bindings`, `harness-secrets`,
   `complete-source-push`).
9. **Tags:** `meta/ctl tag k=v…` and `untag k…`, onto the PATCH's
   `setTags`/`removeTags`.
10. **`update-secret`** merges (`UpdateSecret` applies only the fields
    present), so it's mapped as a PATCH: writable fields (`merge`).
11. **`x-sandbox-use`** goes into discobox's spec and replaces the copied
    wakes list (Upstream, above).
12. **Loading:** the project-level live stream is always loaded; the rest
    is lazy (Live state, above).

## Open items

1. **Absolute paths outside the home** (`/workspace`, `/etc`) aren't
   reachable through `files/`. Through the API they are (`path=/workspace/…`);
   whether the tree needs them, and how, is undecided.
2. **Re-fetching the spec** when a server is upgraded in place: its
   address doesn't change and `info.version` is always `0.1.0`, so dbx9p
   only fetches it again when the connection changes (or it restarts).
   Discobox could put a real version, or a digest, in `info.version`.
3. **`secret-rejections`' key** assumes one rejection per secret, sandbox
   and host; the classifier can't check that.
