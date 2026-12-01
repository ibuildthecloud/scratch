# sandbox.awk: a sandbox's fields (FIELD<tab>value lines) as ctl lines for
# the title bar.
function q(s) {
	gsub(/'/, "''", s)
	return "'" s "'"
}
BEGIN { FS = "\t" }
{
	v = $2
	sub(/ +$/, "", v)
	f[$1] = v
	ord[++n] = $1
}
END {
	t = f["title"]
	if (t == "")
		t = f["name"]
	st = f["display"]
	if (f["program"] != "")
		st = st " " f["program"]
	print "set main/bar/title text=" q(t)
	print "set main/bar/cwd text=" q(f["name"] " · " srv " · " st)
	# The left pane is its agent terminal (bin/term).
}
