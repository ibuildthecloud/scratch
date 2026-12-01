# sidebar.awk: the sidebar's groups as ctl lines. Inputs: the view file
# (words filter=… sort=… group=… nest=on|off), then the sandboxes as
# SERVER<tab> plus a project index line (id name title displayState
# programState parentSandboxId createdAt). servers is every server's name,
# old the groups the sidebar has now, sel the selected sandbox's ID, reqs
# SERVER/ID once per request waiting on you (bin/requests): such a sandbox
# needs you, and its badge says how many.
#
#	filter	active (not stopped or failed; the default), running,
#		blocked (needs you), failed, all
#	sort	newest (the default), oldest, title, state
#	group	server (the default; every server has one, even empty),
#		state, none
#	nest	on (the default): a sandbox goes under its parent when the
#		parent is in the same group
function q(s) {
	gsub(/'/, "''", s)
	return "'" s "'"
}
# A sandbox's state, for grouping and sorting: the order is the rank.
function state(d, p) {
	if (p == "blocked") return "needs-you"
	if (d == "running" && p == "working") return "working"
	if (d == "running" && p == "done") return "done"
	if (d == "running") return "running"
	if (d == "error") return "failed"
	if (d == "" ) return "unknown"
	return d
}
function rank(s) {
	return index(" needs-you working running done starting suspended stopping stopped failed unknown ", " " s " ")
}
function label(g) {
	if (view["group"] == "state") {
		if (g == "needs-you") return "Needs you"
		return toupper(substr(g, 1, 1)) substr(g, 2)
	}
	if (view["group"] == "none") return "Sandboxes"
	return g
}
function shown(d, p) {
	f = view["filter"]
	if (f == "all") return 1
	if (f == "running") return d == "running"
	if (f == "blocked") return p == "blocked"
	if (f == "failed") return d == "error"
	return d != "stopped" && d != "error" && d != ""
}
# before(a, b): a sorts before b.
function before(a, b,    ra, rb) {
	if (view["sort"] == "title" && lower[a] != lower[b]) return lower[a] < lower[b]
	if (view["sort"] == "state") {
		ra = rank(st[a]); rb = rank(st[b])
		if (ra != rb) return ra < rb
	}
	if (view["sort"] == "oldest") return created[a] < created[b]
	return created[a] > created[b]
}
function emit(id, depth,    i, k, pad) {
	if (depth > 32) return
	pad = "  "
	for (i = 0; i < depth; i++) pad = pad "  "
	printf "%ssidebar-item %s%s  label=%s  icon=%s", pad, id, (id == sel ? "  active" : ""), q(title[id]), icon[id]
	if (nreq[srvof[id], id] == 1) printf "  badge=request"
	else if (nreq[srvof[id], id] > 1) printf "  badge='%d requests'", nreq[srvof[id], id]
	else if (st[id] == "needs-you") printf "  badge='needs you'"
	printf "\n"
	for (k = 1; k <= nk[id]; k++) emit(kid[id, k], depth + 1)
}
BEGIN {
	for (i = 1; i <= split(reqs, r, " "); i++) {
		split(r[i], sr, "/")
		nreq[sr[1], sr[2]]++
	}
	FS = "\t"
	view["filter"] = "active"; view["sort"] = "newest"; view["group"] = "server"; view["nest"] = "on"
}
FNR == NR {
	for (i = 1; i <= split($0, w, " "); i++)
		if (split(w[i], kv, "=") == 2) view[kv[1]] = kv[2]
	next
}
{
	srv = $1; id = $2
	# A request waiting on you: it needs you, whatever its program says,
	# and shows whatever its state (one in error can still be asking).
	asks = (srv, id) in nreq
	if (asks) $6 = "blocked"
	if (!shown($5, $6) && !(asks && view["filter"] != "running" && view["filter"] != "failed")) next
	srvof[id] = srv
	t = $4
	if (t == "") t = $3
	title[id] = t
	lower[id] = tolower(t)
	created[id] = $8
	parent[id] = $7
	st[id] = state($5, $6)
	icon[id] = "circle-dot"
	if (st[id] == "suspended") icon[id] = "circle-pause"
	else if (st[id] == "needs-you") icon[id] = "circle-alert"
	else if (st[id] == "working") icon[id] = "loader-circle"
	else if (st[id] == "done") icon[id] = "circle-check"
	else if (st[id] == "failed") icon[id] = "circle-x"
	else if (st[id] == "stopped") icon[id] = "circle-stop"
	else if (st[id] != "running") icon[id] = "loader-circle"
	g = view["group"] == "state" ? st[id] : view["group"] == "none" ? "sandboxes" : srv
	grp[id] = g
	n++
	ids[n] = id
}
END {
	# Groups, in order.
	ng = 0
	if (view["group"] == "state") {
		split("needs-you working running done starting suspended stopping stopped failed unknown", order, " ")
		for (i = 1; i in order; i++) {
			for (j = 1; j <= n; j++) if (grp[ids[j]] == order[i]) { groups[++ng] = order[i]; break }
		}
		# States not in the list, last.
		for (j = 1; j <= n; j++) if (!rank(grp[ids[j]]) && !(grp[ids[j]] in seen)) { seen[grp[ids[j]]] = 1; groups[++ng] = grp[ids[j]] }
	} else if (view["group"] == "none") {
		groups[++ng] = "sandboxes"
	} else {
		for (i = 1; i <= split(servers, s, " "); i++) groups[++ng] = s[i]
	}
	# Sort (insertion; a few hundred at most).
	for (i = 2; i <= n; i++) {
		x = ids[i]
		for (j = i - 1; j >= 1 && before(x, ids[j]); j--) ids[j + 1] = ids[j]
		ids[j + 1] = x
	}
	# Parents and children, within a group.
	for (i = 1; i <= n; i++) {
		id = ids[i]; p = parent[id]
		if (view["nest"] != "off" && p != "" && p != id && (p in grp) && grp[p] == grp[id])
			kid[p, ++nk[p]] = id
		else
			roots[grp[id], ++nr[grp[id]]] = id
	}
	# The same groups in the same order: redraw each. Otherwise start over.
	cur = ""
	for (i = 1; i <= ng; i++) cur = cur (i > 1 ? " " : "") groups[i]
	if (cur != old) {
		for (i = 1; i <= split(old, o, " "); i++) print "delete nav/" o[i]
		for (i = 1; i <= ng; i++) print "new sidebar-group nav/" groups[i] "  label=" q(label(groups[i]))
	}
	for (i = 1; i <= ng; i++) {
		g = groups[i]
		print "tree nav/" g " <<END"
		print "sidebar-group " g "  label=" q(label(g))
		for (k = 1; k <= nr[g]; k++) emit(roots[g, k], 0)
		print "END"
	}
}
