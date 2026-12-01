# links.awk: a sandbox's tags (key=value lines) as ctl lines that show or
# hide the title bar's issue and PR buttons, the one named by mode
# (issue, pr or none) selected. With list=1, it only prints the kinds the
# sandbox has, one per line.
function q(s) {
	gsub(/'/, "''", s)
	return "'" s "'"
}
function button(k, n, what) {
	if (n == "" || repo == "")
		print "set main/bar/" k " selected=off : hidden"
	else
		print "set main/bar/" k " selected=" (mode == k ? "on" : "off") " tooltip=" q(what " " repo "#" n) " : flex-shrink-0"
}
BEGIN { FS = "=" }
$1 == "issue" { issue = $2 }
$1 == "pr" { pr = $2 }
$1 == "repo" { repo = $2 }
END {
	if (list) {
		if (repo != "" && issue != "")
			print "issue"
		if (repo != "" && pr != "")
			print "pr"
		exit
	}
	button("issue", issue, "Issue")
	button("pr", pr, "Pull request")
}
