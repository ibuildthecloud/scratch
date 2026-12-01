# ports.awk: a sandbox's ports (its ports/PORT/FIELD files, read in one
# go; the directory names the port) as what bin/ports prints for mode:
# show (the title bar's ports button and the popover's rows), desktop,
# desklabel or url (with name).
function q(s) {
	gsub(/'/, "''", s)
	return "'" s "'"
}
FILENAME != "/dev/null" {
	n = split(FILENAME, a, "/")
	k = a[n-1]
	v[k, a[n]] = $0
	if (!(k in seen)) {
		seen[k] = 1
		keys[++nk] = k
	}
}
END {
	# The forwarded ones, by port number.
	m = 0
	for (i = 1; i <= nk; i++) {
		k = keys[i]
		if (v[k, "local"] == "")
			continue
		for (j = m; j > 0 && v[o[j], "port"] + 0 > v[k, "port"] + 0; j--)
			o[j+1] = o[j]
		o[j+1] = k
		m++
	}
	if (mode == "desktop" || mode == "desklabel") {
		for (i = 1; i <= m; i++) {
			k = o[i]
			if (v[k, "serviceId"] != "ai.discobox.desktop" || v[k, "url"] == "")
				continue
			if (mode == "desktop")
				print v[k, "url"]
			else
				print q(v[k, "serviceName"] != "" ? v[k, "serviceName"] : "Desktop")
			exit
		}
		exit
	}
	if (mode == "url") {
		if (v[name, "local"] != "" && v[name, "url"] != "")
			print v[name, "url"]
		exit
	}
	if (m == 0)
		print "set main/bar/ports : hidden"
	else
		print "set main/bar/ports tooltip=" q("Forwarded ports (" m ")") " : flex-shrink-0"
	print "tree over/ports/list <<END"
	print "div list  : v-flex gap=2"
	for (i = 1; i <= m; i++) {
		k = o[i]
		url = v[k, "url"]
		icon = "ethernet-port"
		if (url != "")
			icon = "globe"
		if (v[k, "serviceId"] == "ai.discobox.desktop")
			icon = "monitor"
		what = v[k, "protocol"]
		if (v[k, "serviceName"] != "")
			what = v[k, "serviceName"] " · " what
		row = "h-flex items-center gap=10 px=8 py=6 rounded-md text-sm"
		if (url != "")
			print "  div p" k "  tag=" q("port:" k) "  on=click  : " row " cursor-pointer hover:bg=accent"
		else
			print "  div p" k "  : " row
		print "    icon i  name=" icon "  : text-color=muted-foreground flex-shrink-0"
		print "    text t  text=" q(":" v[k, "port"] " → localhost:" v[k, "local"]) "  : flex-1 whitespace-nowrap"
		print "    text s  text=" q(what) "  : text-xs text-color=muted-foreground whitespace-nowrap"
	}
	print "END"
}
