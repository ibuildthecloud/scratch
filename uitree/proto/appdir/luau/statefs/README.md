# statefs

An app's client state, served over 9P2000: one statefs per running app, on
the host. The app's runtime mounts it at `/mnt/state`; a developer mounts it
on Linux to look at and edit the state.

	statefs -listen PATH -persist DIR

`PATH` is a unix socket, made mode 0600 (a stale socket there is replaced;
a live one is refused). SIGINT or SIGTERM stops it and removes the socket.

	9mount "unix!$XDG_RUNTIME_DIR/app-state.sock" ~/uitree/app-state

## The tree

	persist/...   files and directories kept in DIR: a file here is a file there
	session/...   the same, in memory only: gone when statefs stops
	events        what changed, as a stream

A file holds bytes (the runtime keeps JSON; statefs doesn't look). Make a
file or directory with create (DMDIR for a directory), remove one with
remove (a directory must be empty). `persist`, `session` and `events` can't
be removed, nothing can be made in the root, and `events` can't be written.
A file can be renamed within its directory (wstat), which is a `delete` and
an `update`.

Every file is mode 0666 and every directory 0777, owned by the user running
statefs: the socket is the access control. (A plain `9mount` shows them as
nobody's, so only the open "other" bits let you write; `9mount -i` shows
them as yours.)

## A write is applied at clunk

An open for writing gets its own copy of the file: from the contents at
open, or empty with OTRUNC or for a create. Writes change that copy (at
their offsets), and when the fid is clunked the copy becomes the file's
contents, as one change. So `echo '"group"' >persist/view`, which a shell
may do in several writes, is seen by nobody half done, and is one event.

- An open that writes nothing changes nothing; one with OTRUNC empties the
  file.
- Creating a file that is there opens it truncated, as Plan 9's create does.
- A wstat of the length (Linux truncates that way) goes to the opens that
  are writing the file, or, if none is, is applied at once.
- Reads see the contents as they were at open (an open for writing reads
  its own copy).
- Contents identical to the old are no change: no event, no new version.

A commit to `persist/` is written to DIR as a temporary file, synced, and
renamed over the old one; directories are made and removed there too. DIR
is loaded at start (left-over temporary files, `.statefs-tmp-*`, are
removed). A commit's disk error can only be logged: 9P has no answer to a
failed clunk.

Stat gives real lengths and the commit time as the modification time; a
file's qid version goes up with each commit, and a directory's with each
entry made or removed.

## events

Each open is a subscription with its own queue. Lines:

	resync - seq=N        first: N is the last event's seq (0 at start)
	update PATH seq=N     a file committed, or created
	mkdir PATH seq=N      a directory created
	delete PATH seq=N     a file or directory removed
	lost - seq=N          this subscriber fell behind: see below

PATH is from the root without a leading slash: `persist/selected`,
`session/answer/x/scope`. It is quoted as rc does when it has to be (a
space, a quote, `=`...: `'my file'`, a quote doubled). seq goes up by one
per event across the server, whoever made the change.

A created file's `update` comes at its clunk, with what was written, so a
new value is one event.

A read blocks until there is a line, and returns as many whole lines as fit
in its count; a line longer than the count comes back over several reads (so
`dd bs=1`, which is how Linux reads a stream, works). The offset is ignored.
A Tflush ends a blocked read, and the subscription goes on.

A subscriber 10000 lines behind loses them: its queue is replaced by
`lost - seq=N`, N the event that overflowed it, and the stream goes on with
the events after N. It should read the tree again.
