# live.awk: a uitree document, less the props the app directory's `live`
# file names (`PATH PROP` per line), so runtime data isn't saved with the
# design. Run by runner.rc's save, in the app directory, in Plan 9 awk.
#
# A node's path comes from the names of the lines above it (two spaces of
# indent per level, the root at none). Here-value bodies (prop=<<TAG) follow
# their line in the order their props appear, each ending at a line that is
# just its TAG; a dropped prop's body is dropped with it.
BEGIN {
	while ((getline l < "live") > 0) {
		if (l ~ /^[ \t]*(#|$)/)
			continue
		split(l, a, /[ \t]+/)
		drop[a[1] " " a[2]] = 1
	}
	nb = 0
}
nb > 0 {
	if (!skip[cur])
		print
	if ($0 == tag[cur]) {
		cur++
		if (cur > nb)
			nb = 0
	}
	next
}
{
	n = match($0, /[^ ]/) - 1
	depth = int(n / 2)
	name[depth] = $2
	p = ""
	for (i = 1; i <= depth; i++)
		p = p (i > 1 ? "/" : "") name[i]
	line = $0
	rest = $0
	while (match(rest, /[A-Za-z0-9_-]+=<<[A-Za-z0-9_]+/)) {
		tok = substr(rest, RSTART, RLENGTH)
		prop = tok; sub(/=.*/, "", prop)
		t = tok; sub(/.*<</, "", t)
		nb++
		tag[nb] = t
		skip[nb] = ((p " " prop) in drop)
		rest = substr(rest, RSTART + RLENGTH)
	}
	cur = 1
	for (k in drop) {
		split(k, a, " ")
		if (a[1] == p)
			gsub(" +" a[2] "=('([^']|'')*'|[^ ]*)", "", line)
	}
	print line
}
