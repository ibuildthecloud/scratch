# say.awk: TEXT (stdin) as a notify line of type t, quoted for ctl, unless
# it holds the secret value being sent ($secretval; see bin/say).
{ s = s (NR > 1 ? " " : "") $0 }
END {
	v = ENVIRON["secretval"]
	if (v != "" && index(s, v)) s = "The server refused it (its message quoted the value, so it is not shown here)"
	gsub(/'/, "''", s)
	printf "notify '%s' type=%s\n", s, t
}
