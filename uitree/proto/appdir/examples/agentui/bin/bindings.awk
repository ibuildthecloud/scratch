# bindings.awk: a secret's bindings as the bindings dialog's ctl lines.
# Inputs: the project's index, the secret's name, its harness configs'
# names, then each binding's fields (…/secret-bindings/BID/FIELD). The
# words are the discobox TUI's (cli/internal/tui/secrets.go).
BEGIN { FS = "\t" }
FILENAME ~ /\/index$/ { tt[$1] = $3 != "" ? $3 : $2; next }
FILENAME ~ /\/secrets\// { name = $0; next }
FILENAME ~ /\/harness-configs\// { n = split(FILENAME, a, "/"); hc[a[n-1]] = $0; next }
FILENAME != "/dev/null" {
	n = split(FILENAME, a, "/")
	id = a[n-1]
	if (!(id in seen)) { seen[id] = 1; ids[++nb] = id }
	v[id, a[n]] = $0
}
function cell(s) { gsub(/\t/, " ", s); return s }
END {
	print "set over/bindings title=" q("Bindings of " name)
	print "set over/bindings/sum text=" q(nb == 0 ? "Nothing is bound to it." : nb == 1 ? "1 binding stands on it." : nb " bindings stand on it.")
	print "set over/bindings/list value='' rows=<<END"
	for (i = 1; i <= nb; i++) {
		x = ids[i]
		u = v[x, "use"] == "true"; g = v[x, "delegate"] == "true"
		var = v[x, "envVar"] != "" ? v[x, "envVar"] : "—"
		how = v[x, "raw"] != "" && v[x, "raw"] != "none" ? "the value itself" : u && g ? "uses, and given on" : g ? "given on" : "a sentinel"
		if (v[x, "parentId"] != "") how = how " · handed on"
		k = v[x, "targetKind"]; t = v[x, "targetId"]
		who = k == "sandbox" ? "discobox " (t in tt ? tt[t] : t) : k == "project" ? "every discobox in the project" : k == "harnessConfig" ? "harness " (t in hc ? hc[t] : t) : k " " t
		e = v[x, "expiresAt"]
		lapse = e == "" ? "never" : epoch(e) <= now ? "lapsed " ago(e) : within(e)
		printf "%s\t%s\t%s\t%s\t%s\n", x, cell(var), how, cell(who), lapse
	}
	print "END"
}
