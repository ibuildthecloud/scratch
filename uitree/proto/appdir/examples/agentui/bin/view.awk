# view.awk: the view file (words KEY=VALUE) with one menu choice applied:
# id=view-KEY-VALUE sets KEY, id=view-nest toggles nesting. Without id it
# prints the view as is. Prints the new view, all keys, one line.
BEGIN { v["filter"] = "active"; v["sort"] = "newest"; v["group"] = "server"; v["nest"] = "on" }
{ for (i = 1; i <= NF; i++) if (split($i, kv, "=") == 2) v[kv[1]] = kv[2] }
END {
	if (id == "view-nest")
		v["nest"] = v["nest"] == "off" ? "on" : "off"
	else if (id ~ /^view-[a-z]+-/) {
		k = id; sub(/^view-/, "", k); val = k; sub(/-.*/, "", k); sub(/^[a-z]+-/, "", val)
		if (k in v) v[k] = val
	}
	print "filter=" v["filter"], "sort=" v["sort"], "group=" v["group"], "nest=" v["nest"]
}
