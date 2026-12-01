# secrets.awk: a project's secrets as the secrets dialog's table rows
# (ID, then Name, Kind, Format, Sent to, Bindings, Value, Binding limit,
# Created). Inputs:
# the project's index (sandbox titles), each secret's fields
# (…/secrets/SID/FIELD, …/routes/N/hosts|blocked), each binding's
# (…/secret-bindings/BID/secretId|targetKind|targetId) and each refresh
# request's secretId. The words are the discobox TUI's
# (cli/internal/tui/secrets.go).
BEGIN { FS = "\t" }
FILENAME ~ /\/index$/ { tt[$1] = $3 != "" ? $3 : $2; next }
FILENAME ~ /\/approval-requests\// { asked[$0] = 1; next }
FILENAME ~ /\/harness-configs\// { n = split(FILENAME, a, "/"); hc[a[n-1]] = $0; next }
FILENAME ~ /\/secret-bindings\// {
	n = split(FILENAME, a, "/")
	b[a[n-1], a[n]] = $0
	if (!(a[n-1] in bseen)) { bseen[a[n-1]] = 1; bids[++nb] = a[n-1] }
	next
}
FILENAME ~ /\/secrets\// {
	n = split(FILENAME, a, "/")
	for (i = 1; i <= n && a[i] != "secrets"; i++)
		;
	id = a[i+1]
	if (!(id in seen)) { seen[id] = 1; ids[++ns] = id }
	f = a[i+2]
	for (j = i + 3; j <= n; j++) f = f "/" a[j]
	if (f ~ /\/hosts$/) {
		r = f; sub(/\/hosts$/, "", r)
		hosts[id, r] = (id, r) in hosts ? hosts[id, r] ", " list($0) : list($0)
	} else if (f ~ /\/blocked$/) {
		r = f; sub(/\/blocked$/, "", r)
		blocked[id, r] = $0
	} else
		v[id, f] = (id, f) in v ? v[id, f] " " $0 : $0
}
function cell(s) { gsub(/\t/, " ", s); return s }
END {
	# Bindings per secret, and who holds them.
	for (i = 1; i <= nb; i++) {
		x = bids[i]; sid = b[x, "secretId"]
		nbind[sid]++
		k = b[x, "targetKind"]; t = b[x, "targetId"]
		who = k == "sandbox" ? (t in tt ? tt[t] : t) : k == "project" ? "every discobox" : k == "harnessConfig" ? "harness " (t in hc ? hc[t] : t) : t
		if ((sid, who) in held) continue
		held[sid, who] = 1
		if (++nh[sid] <= 2)
			holders[sid] = holders[sid] (holders[sid] == "" ? "" : ", ") who
	}
	# By name.
	for (i = 2; i <= ns; i++) {
		x = ids[i]
		for (j = i - 1; j >= 1 && tolower(v[x, "name"]) < tolower(v[ids[j], "name"]); j--) ids[j + 1] = ids[j]
		ids[j + 1] = x
	}
	print "set over/secrets/top/n text=" q(ns == 0 ? "No secrets in this project yet: New secret stores one." : ns == 1 ? "1 secret" : ns " secrets")
	print "set over/secrets/list rows=<<END"
	for (i = 1; i <= ns; i++) {
		x = ids[i]
		to = ""
		for (r = 0; (x, "routes/" r) in hosts; r++) {
			h = hosts[x, "routes/" r] (blocked[x, "routes/" r] == "true" ? " (blocked)" : "")
			if (h == "" || (x, h) in tos) continue
			tos[x, h] = 1
			to = to (to == "" ? "" : "; ") h
		}
		if (to == "") to = "sent nowhere"
		bind = nbind[x] == 0 ? "—" : (nbind[x] == 1 ? "1 binding" : nbind[x] " bindings") " · " holders[x] (nh[x] > 2 ? " and " (nh[x] - 2) " more" : "")
		st = v[x, "staleAt"]
		if (v[x, "type"] == "oauth") val = "renews itself"
		else if (st != "" && epoch(st) <= now) val = "stale " ago(st)
		else if (st != "") val = "stale " within(st)
		else val = "never goes stale"
		if (x in asked) val = val " · refresh asked"
		upd = v[x, "valueUpdatedAt"] != "" ? v[x, "valueUpdatedAt"] : v[x, "updatedAt"]
		if (upd != "") val = val " · set " ago(upd)
		lim = v[x, "maxBindingTTLSeconds"] + 0 == 0 ? "no limit" : "at most " dur(v[x, "maxBindingTTLSeconds"])
		fmt = v[x, "format"] != "" ? v[x, "format"] : "from the value"
		made = v[x, "createdAt"] != "" ? ago(v[x, "createdAt"]) : ""
		printf "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", x, cell(v[x, "name"]), v[x, "type"], cell(fmt), cell(to), cell(bind), val, lim, made
	}
	print "END"
}
