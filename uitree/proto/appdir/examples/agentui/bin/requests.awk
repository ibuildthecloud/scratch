# requests.awk: every default project's inbox as the ctl lines bin/requests
# prints, and the lines of `out` (.appdir/requests.tsv). Inputs: each
# project's index (for sandbox titles), then each inbox entry's files,
# read in one go; a file's path says whose it is:
#
#	/mnt/discobox/servers/SRV/projects/PID/index
#	…/projects/PID/approval-requests/KEY/kind|json
#	…/projects/PID/approval-requests/KEY/KIND/FIELD
#	…/projects/PID/approval-requests/KEY/KIND/PART/routes/N/hosts|paths|methods
#
# The words are the discobox TUI's (cli/internal/tui/credentials.go).
# q, epoch, ago, list and where are bin/reqlib.awk's.
function title(srv, id) {
	if (id == "") return ""
	if ((srv, id) in tt) return tt[srv, id]
	return id
}
BEGIN { FS = "\t" }
FILENAME ~ /\/index$/ {
	n = split(FILENAME, a, "/")
	tt[a[n-3], $1] = $3 != "" ? $3 : $2
	next
}
FILENAME != "/dev/null" {
	n = split(FILENAME, a, "/")
	for (i = 1; i <= n && a[i] != "approval-requests"; i++)
		;
	k = a[i-3] SUBSEP a[i+1]
	if (!(k in seen)) {
		seen[k] = 1
		keys[++nk] = k
		srv[k] = a[i-3]; pid[k] = a[i-1]; key[k] = a[i+1]
	}
	f = a[i+3]
	for (j = i + 4; j <= n; j++) f = f "/" a[j]
	if (a[i+2] == "json") {
		if (index($0, "\"use\":{")) parts[k] = parts[k] " use"
		if (index($0, "\"delegate\":{")) parts[k] = parts[k] " delegate"
		next
	}
	if (a[i+2] == "kind") f = "kind"
	v[k, f] = (k, f) in v ? v[k, f] " " $0 : $0
}
END {
	# Newest first.
	for (i = 1; i <= nk; i++) at[keys[i]] = epoch(v[keys[i], "createdAt"])
	for (i = 2; i <= nk; i++) {
		x = keys[i]
		for (j = i - 1; j >= 1 && at[x] > at[keys[j]]; j--) keys[j + 1] = keys[j]
		keys[j + 1] = x
	}
	printf "" > out
	nb = 0
	for (i = 1; i <= nk; i++) {
		k = keys[i]; kind = v[k, "kind"]; s = srv[k]
		sb = v[k, "sandboxId"] != "" ? v[k, "sandboxId"] : v[k, "requesterSandboxId"]
		box = title(s, sb)
		name = v[k, "name"] != "" ? v[k, "name"] : v[k, "envName"]
		if (name == "") name = "a credential"
		if (kind == "credential") {
			K[k] = "credential request"; icon[k] = "key-round"
			subj[k] = name
			if (v[k, "name"] != "" && v[k, "envName"] != "") what = v[k, "name"] " (" v[k, "envName"] ")"
			else what = name
			if (parts[k] ~ /use/ && parts[k] ~ /delegate/) subj[k] = name " · to use and to delegate"
			else if (parts[k] ~ /delegate/) subj[k] = name " · to delegate"
			line[k] = "Discobox “" box "” asked for “" what "”."
			if (parts[k] ~ /use/ && where(k, "use") != "") wh[k] = "This box: " where(k, "use")
			if (parts[k] ~ /delegate/ && where(k, "delegate") != "") wh[k] = wh[k] (wh[k] == "" ? "" : "\n") "Its workers: " where(k, "delegate")
			why[k] = v[k, "justification"] != "" ? "Purpose: " v[k, "justification"] : ""
			act[k] = "answer"
		} else if (kind == "trust") {
			K[k] = "trust request"; icon[k] = "shield-check"
			subj[k] = "trust of " v[k, "host"]
			line[k] = "Discobox “" box "” asked to trust " v[k, "host"] "."
			why[k] = v[k, "justification"] != "" ? "Reason (box's words): " v[k, "justification"] : ""
			act[k] = "answer"
		} else if (kind == "refresh") {
			K[k] = "refresh request"; icon[k] = "refresh-cw"
			subj[k] = v[k, "secretName"] != "" ? v[k, "secretName"] : v[k, "secretId"]
			line[k] = "“" subj[k] "” needs a new value: " (v[k, "cause"] == "stale" ? "its value is past the lifetime it was given." : "an upstream refused its value.")
			why[k] = "Needed by " (sb != "" ? "“" box "”" : "the control plane") "."
			act[k] = "refresh"
		} else if (kind == "adoption") {
			K[k] = "adoption request"; icon[k] = "users-round"
			child = v[k, "childName"] != "" ? v[k, "childName"] : title(s, v[k, "childSandboxId"])
			req = v[k, "requesterName"] != "" ? v[k, "requesterName"] : box
			subj[k] = "adoption of " child
			line[k] = "Let “" req "” lead “" child "”?" (v[k, "readOnly"] == "true" ? " The target has wider egress. The requesting box may only read it." : "")
			why[k] = v[k, "justification"] != "" ? "Reason (box's words): " v[k, "justification"] : ""
			act[k] = "approve"
		} else if (kind == "apiAccess") {
			K[k] = "API access request"; icon[k] = "plug"
			subj[k] = "discobox API access"
			line[k] = "Discobox “" box "” asked for discobox API access."
			why[k] = v[k, "justification"] != "" ? "Reason (box's words): " v[k, "justification"] : ""
			act[k] = "approve"
		} else
			continue
		nb++
		printf "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s, pid[k], key[k], kind, v[k, "id"], sb, box, subj[k] > out
	}
	close(out)
	tip = nb == 0 ? "Requests: nothing is waiting" : nb == 1 ? "Requests: 1 waiting" : "Requests: " nb " waiting"
	print "set nav/header/reqs count=" nb
	print "set nav/header/reqs/btn tooltip=" q(tip)
	print "set over/requests/body/sum text=" q(nb == 0 ? "Nothing is waiting." : nb == 1 ? "1 waiting on you" : nb " waiting on you")
	print "tree over/requests/body/list <<END"
	print "scroll list  : flex-1 min-h=0"
	print "  div cards  : v-flex gap=8 pr=4"
	for (i = 1; i <= nk; i++) {
		k = keys[i]
		if (!(k in K)) continue
		t = "'" srv[k] ":" key[k] "'"
		print "    div c" i "  : v-flex gap=6 p=12 rounded-lg border-1 border-color=border"
		print "      div h  : h-flex items-center gap=8"
		print "        icon i  name=" icon[k] "  : text-color=muted-foreground flex-shrink-0"
		print "        text k  text=" q(K[k]) "  : text-xs font-medium text-color=muted-foreground flex-1"
		print "        text at  text=" q(ago(v[k, "createdAt"]) " · " srv[k]) "  : text-xs text-color=muted-foreground"
		print "      text s  text=" q(subj[k]) "  : text-sm font-semibold"
		print "      text l  text=" q(line[k]) "  : text-xs"
		if (wh[k] != "") {
			n = split(wh[k], ws, "\n")
			for (j = 1; j <= n; j++)
				print "      text w" j "  text=" q(ws[j]) "  : text-xs font-family=Hack text-color=muted-foreground"
		}
		if (why[k] != "")
			print "      text y  text=" q(why[k]) "  : text-xs text-color=muted-foreground"
		print "      div a  : h-flex justify-end gap=6 pt=4"
		if (act[k] == "refresh")
			print "        button no  outline  sm  label=Dismiss  tag='req:dismiss:" srv[k] ":" key[k] "'"
		else
			print "        button no  outline  sm  label=Deny  tag='req:deny:" srv[k] ":" key[k] "'"
		if (act[k] == "answer")
			print "        button go  primary  sm  label='Answer…'  tag='req:answer:" srv[k] ":" key[k] "'"
		else if (act[k] == "refresh")
			print "        button go  primary  sm  label='Refresh…'  tag='req:refresh:" srv[k] ":" key[k] "'"
		else
			print "        button go  primary  sm  label=Approve  tag='req:approve:" srv[k] ":" key[k] "'"
	}
	if (nb == 0)
		print "    text none  text='Nothing is waiting. Requests from your discoboxes show here.'  : text-sm text-color=muted-foreground py=24 text-center"
	print "END"
}
