# viewmenu.awk: the view file as the ctl lines that set the view panel
# (over/viewmenu: a popover under the header's filter button, one column
# per choice) to the current choices.
BEGIN { v["filter"] = "active"; v["sort"] = "newest"; v["group"] = "server"; v["nest"] = "on" }
{ for (i = 1; i <= NF; i++) if (split($i, kv, "=") == 2) v[kv[1]] = kv[2] }
END {
	print "set over/viewmenu/cols/show/filter value=" v["filter"]
	print "set over/viewmenu/cols/sort/sort value=" v["sort"]
	print "set over/viewmenu/cols/group/group value=" v["group"]
	print "set over/viewmenu/nest value=" (v["nest"] == "off" ? "off" : "on")
}
