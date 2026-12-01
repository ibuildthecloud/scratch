# answer.awk: one inbox request as the answer dialog (over/answer), and
# `out` (.appdir/answer.req: FIELD<tab>VALUE lines, server project kind
# id sandbox env parts name host, for its buttons). Inputs (bin/answer): the project's index, the request's files
# (…/approval-requests/KEY/…), and for a credential request the project's
# secrets (…/secrets/SID/name|type|routes/N/hosts), for a trust request
# its certificates (…/KIND/observedChain/N/… and suppliedCA/…).
#
# The choices and their words are the discobox TUI's
# (cli/internal/tui/credential_approval.go, trusts.go): an answer decides
# every part the request has (use: this box; delegate: its workers), names
# the secret, how long, and for the use part whether it replaces or adds
# to what the box holds; a trust pins a certificate for a while.
BEGIN { FS = "\t" }
FILENAME ~ /\/index$/ {
	tt[$1] = $3 != "" ? $3 : $2
	next
}
FILENAME ~ /\/secrets\// {
	n = split(FILENAME, a, "/")
	for (i = 1; i <= n && a[i] != "secrets"; i++)
		;
	id = a[i+1]
	if (!(id in sname)) sids[++ns] = id
	if (a[n] == "name") sname[id] = $0
	else if (a[n] == "type") stype[id] = $0
	else if (a[n] == "hosts") {
		m = split(list($0), hs, ", ")
		for (j = 1; j <= m; j++) {
			if ((id, hs[j]) in shas) continue
			shas[id, hs[j]] = 1
			shosts[id] = shosts[id] (shosts[id] == "" ? "" : ", ") hs[j]
		}
	}
	next
}
FILENAME != "/dev/null" {
	n = split(FILENAME, a, "/")
	for (i = 1; i <= n && a[i] != "approval-requests"; i++)
		;
	pid = a[i-1]; key = a[i+1]
	if (a[i+2] == "json") {
		if (index($0, "\"use\":{")) parts = parts " use"
		if (index($0, "\"delegate\":{")) parts = parts " delegate"
		next
	}
	f = a[i+2] == "kind" ? "kind" : a[i+3]
	for (j = i + 4; j <= n; j++) f = f "/" a[j]
	v[key, f] = (key, f) in v ? v[key, f] " " $0 : $0
}
# covers: whether secret id may be sent to host: an exact name, `*`, or
# `*.suffix` for a name strictly beneath suffix (ADR 26-10-27-939).
function covers(id, host,    h, t) {
	if ((id, host) in shas || (id, "*") in shas) return 1
	for (h = host; (t = index(h, ".")) > 0; ) {
		h = substr(h, t + 1)
		if ((id, "*." h) in shas) return 1
	}
	return 0
}
# usable: whether a secret may be sent to every host the request asks
# for, as the TUI offers only those (it checks paths too; the server
# refuses an answer whose secret doesn't cover the routes).
function usable(id,    i) {
	for (i = 1; i <= nrh; i++)
		if (!covers(id, rh[i])) return 0
	return 1
}
function field(name, label, desc) {
	printf "      field %s  label=%s", name, q(label)
	if (desc != "") printf "  description=%s", q(desc)
	printf "\n"
}
function items(t) {
	print "items=<<END"
	printf "%s", t
	print "END"
}
# The dialog is emptied first: a select updated in place takes its value
# before its items, and refuses one the old items don't have.
END {
	k = key; kind = v[k, "kind"]
	box = v[k, "sandboxId"] in tt ? tt[v[k, "sandboxId"]] : v[k, "sandboxId"]
	asked = ago(v[k, "createdAt"])
	name = v[k, "name"] != "" ? v[k, "name"] : v[k, "envName"]
	printf "server\t%s\nproject\t%s\nkind\t%s\nid\t%s\nsandbox\t%s\nenv\t%s\nparts\t%s\nname\t%s\nhost\t%s\n", srv, pid, kind, v[k, "id"], v[k, "sandboxId"], v[k, "envName"], substr(parts, 2), name, v[k, "host"] > out
	close(out)
	if (kind == "credential") {
		what = v[k, "name"] != "" && v[k, "envName"] != "" ? v[k, "name"] " (" v[k, "envName"] ")" : name
		print "tree over/answer <<TREE\ndialog answer\nTREE"; print "tree over/answer <<TREE"
		print "dialog answer  overlay-closable  keyboard  title='Credential request'  width=660"
		print "  div body  : v-flex gap=12"
		print "    text ask  text=" q("Discobox “" box "” asked for “" what "”.") "  : text-sm"
		print "    text at  text=" q("On " srv (asked != "" ? " · asked " asked : "") (v[k, "ttlSeconds"] != "" ? " · for " dur(v[k, "ttlSeconds"]) : "")) "  : text-xs text-color=muted-foreground"
		np = split(substr(parts, 2), ps, " ")
		for (i = 1; i <= np; i++) {
			print "    div " ps[i] "  : v-flex gap=2 px=10 py=8 rounded-md bg=muted"
			h = ps[i] == "use" ? "Access for this box, in " (v[k, "envName"] != "" ? v[k, "envName"] : "its variable") : "Access for its workers: to give it to the discoboxes it creates"
			print "      text h  text=" q(h) "  : text-xs font-semibold"
			w = where(k, ps[i])
			print "      text r  text=" q(w != "" ? w : "no routes named: the secret's own") "  : text-xs font-family=Hack"
		}
		if (v[k, "justification"] != "")
			print "    text why  text=" q("Purpose: " v[k, "justification"]) "  : text-xs text-color=muted-foreground"
		print "    form f  labels=side  label-width=150"
		# The hosts it asks for, over every part.
		nrh = 0
		for (i = 1; i <= np; i++)
			for (j = 0; (k, ps[i] "/routes/" j "/hosts") in v; j++) {
				m = split(list(v[k, ps[i] "/routes/" j "/hosts"]), hs, ", ")
				for (x = 1; x <= m; x++)
					if (!(hs[x] in rhs)) { rhs[hs[x]] = 1; rh[++nrh] = hs[x] }
			}
		# Secrets that may be sent there: the one named as the request
		# names it first.
		t = ""; first = ""
		for (pass = 1; pass <= 2; pass++)
			for (i = 1; i <= ns; i++) {
				id = sids[i]
				if ((pass == 1) != (sname[id] == name) || !usable(id)) continue
				t = t id "\t" sname[id] " · " (shosts[id] != "" ? shosts[id] : "sent nowhere") "\n"
				if (first == "") first = id
			}
		if (t == "") { t = "-\tNo compatible saved credential: add one in Secrets\n"; first = "-" }
		field("cred", "Credential", "Approving gives the box a sentinel for it, never its value.")
		printf "        select in  searchable  value=%s  ", first
		items(t)
		# Lifetime: what it asked for, else an hour.
		life = v[k, "ttlSeconds"] != "" ? v[k, "ttlSeconds"] + 0 : 3600
		t = ""
		split("900 3600 28800 86400 604800 2592000", pre, " ")
		for (i = 1; i in pre; i++) {
			if (pre[i] + 0 == life && v[k, "ttlSeconds"] != "") continue
			t = t pre[i] "\t" dur(pre[i]) "\n"
		}
		if (v[k, "ttlSeconds"] != "") t = life "\t" dur(life) " · requested\n" t
		t = t "0\tforever · within the secret's limit\n"
		field("life", "Lifetime", "")
		printf "        select in  value=%s  ", life
		items(t)
		if (parts ~ /use/) {
			add = v[k, "use/add"] == "true"
			field("bind", "Existing bindings", "")
			printf "        select in  value=%s  ", add ? "add" : "replace"
			items("replace\tReplace existing bindings\nadd\tAppend to existing bindings\n")
		}
		# Each part: its decision, and the route scope it is granted.
		for (i = 1; i <= np; i++) {
			field(ps[i], ps[i] == "use" ? "This box" : "Its workers", "")
			print "        div x  : h-flex items-center gap=12"
			printf "          radio-group dec  dir=row  value=approve  "
			items("approve\tApprove\ndeny\tDeny\n")
			printf "          select scope  value=routes  "
			items("routes\tRequested routes\nhosts\tRequested hosts · any method and path\nanywhere\tAnywhere · limited by credential scope\n")
		}
		e = ""
		if (parts ~ /use/)
			e = (v[k, "use/add"] == "true") ? "Approving adds these routes alongside the existing rules for “" name "” in this box." : "Approving replaces any existing rules for “" name "” in this box, across all variables."
		if (parts ~ /delegate/)
			e = e (e == "" ? "" : " ") "Approval replaces its workers' rules for " name "."
		e = e " An answer decides every part; Deny leaves the box as it is."
		print "    text effect  text=" q(e) "  : text-xs text-color=muted-foreground"
		print "  div actions  : h-flex justify-end gap=8 pt=8"
		print "    button cancel  outline  label=Cancel  tag=ans:cancel"
		print "    button deny  outline  label=Deny  tag=ans:deny"
		print "    button ok  primary  label=Approve  tag=ans:approve"
		print "TREE"
	} else if (kind == "trust") {
		host = v[k, "host"]
		print "tree over/answer <<TREE\ndialog answer\nTREE"; print "tree over/answer <<TREE"
		print "dialog answer  overlay-closable  keyboard  title=" q("Trust " host "?") "  description='Trust is for this host and this box only, and always expires.'  width=600"
		print "  div body  : v-flex gap=12"
		print "    text ask  text=" q("Discobox “" box "” asked to trust " host ".") "  : text-sm"
		print "    text at  text=" q("On " srv (asked != "" ? " · asked " asked : "")) "  : text-xs text-color=muted-foreground"
		if (v[k, "justification"] != "")
			print "    text why  text=" q("Reason (box's words): " v[k, "justification"]) "  : text-xs text-color=muted-foreground"
		# The pins: the CA the agent supplied, each CA in the chain from
		# its end, then the leaf's key. The default is the server's:
		# supplied CA, else a self-signed CA in the chain, else the key.
		t = ""; def = ""
		if (v[k, "suppliedCA/sha256"] != "") {
			t = t "ca:" v[k, "suppliedCA/sha256"] "\tTrust by the CA the agent supplied · " v[k, "suppliedCA/subject"] "\n"
			def = "ca:" v[k, "suppliedCA/sha256"]
		}
		for (n = 0; (k, "observedChain/" n "/sha256") in v; n++)
			;
		chain = ""
		for (i = n - 1; i >= 0; i--) {
			c = "observedChain/" i "/"
			chain = chain (chain == "" ? "" : " ← ") v[k, c "subject"]
			if (v[k, c "isCA"] != "true") continue
			t = t "ca:" v[k, c "sha256"] "\tTrust by its CA · " v[k, c "subject"] "\n"
			if (def == "" && v[k, c "selfSigned"] == "true") def = "ca:" v[k, c "sha256"]
		}
		if (n > 0) {
			t = t "leaf-spki:" v[k, "observedChain/0/spkiSha256"] "\tTrust by its key · breaks when the host rotates its key\n"
			if (def == "") def = "leaf-spki:" v[k, "observedChain/0/spkiSha256"]
		}
		if (t == "") { t = "-\tThe host showed no certificate\n"; def = "-" }
		if (chain != "")
			print "    text chain  text=" q("It showed: " chain) "  : text-xs font-family=Hack text-color=muted-foreground"
		print "    form f  labels=side  label-width=150"
		field("pin", "Trust by", "")
		printf "        select in  value=%s  ", def
		items(t)
		g = v[k, "grantTTLSeconds"] + 0
		t = ""
		if (g > 0 && g <= 2592000 && g != 3600 && g != 86400 && g != 604800 && g != 2592000) t = g "\t" dur(g) " · asked\n"
		t = t "3600\t1 hour" (g == 3600 ? " · asked" : "") "\n86400\t1 day" (g == 86400 ? " · asked" : "") "\n604800\t1 week" (g == 604800 ? " · asked" : "") "\n2592000\t1 month" (g == 2592000 ? " · asked" : "") "\n"
		field("dur", "Duration", "")
		printf "        select in  value=%s  ", (g > 0 && g <= 2592000) ? g : 3600
		items(t)
		print "    text effect  text=" q("This box may connect to " host " using this trust for the time chosen. Trust always expires. Deny leaves this host refused; other hosts and boxes are unaffected.") "  : text-xs text-color=muted-foreground"
		print "  div actions  : h-flex justify-end gap=8 pt=8"
		print "    button cancel  outline  label=Cancel  tag=ans:cancel"
		print "    button deny  outline  label=Deny  tag=ans:deny"
		print "    button ok  primary  label=Approve  tag=ans:approve"
		print "TREE"
	}
}
