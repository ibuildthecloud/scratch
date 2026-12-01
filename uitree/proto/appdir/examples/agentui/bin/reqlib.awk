# reqlib.awk: functions bin/requests.awk and bin/answer.awk share, over a
# request's fields as they read them: v[KEY, FIELD], FIELD a path below
# the request's object (name, use/routes/0/hosts). now is the time, in
# seconds since 1970.
function q(s) {
	gsub(/'/, "''", s)
	return "'" s "'"
}
# epoch: an RFC 3339 time as seconds since 1970 (days from civil).
function epoch(s,    y, m, d, t, off, era, yoe, mp, doy, doe) {
	y = substr(s, 1, 4) + 0; m = substr(s, 6, 2) + 0; d = substr(s, 9, 2) + 0
	t = substr(s, 20)
	sub(/^\.[0-9]+/, "", t)
	off = 0
	if (t ~ /^[+-][0-9][0-9]:[0-9][0-9]$/) {
		off = substr(t, 2, 2) * 3600 + substr(t, 5, 2) * 60
		if (substr(t, 1, 1) == "+") off = -off
	}
	if (m <= 2) y--
	era = int(y / 400); yoe = y - era * 400
	mp = (m + 9) % 12; doy = int((153 * mp + 2) / 5) + d - 1
	doe = yoe * 365 + int(yoe / 4) - int(yoe / 100) + doy
	return (era * 146097 + doe - 719468) * 86400 + substr(s, 12, 2) * 3600 + substr(s, 15, 2) * 60 + substr(s, 18, 2) + off
}
function ago(s,    n) {
	if (s == "") return ""
	n = now - epoch(s)
	if (n < 60) return "just now"
	if (n < 3600) return int(n / 60) "m ago"
	if (n < 86400) return int(n / 3600) "h ago"
	return int(n / 86400) "d ago"
}
# list: a field holding a list, as JSON (["a","b"]) or lines (read
# joined by spaces), as "a, b".
function list(s) {
	if (s ~ /^\[/) {
		gsub(/^\[|\]$/, "", s)
		gsub(/"/, "", s)
		gsub(/,/, ", ", s)
	} else
		gsub(/ +/, ", ", s)
	return s
}
# where: a part's routes, each "METHODS HOSTS PATHS", joined by "; ".
function where(k, part,    i, r, w) {
	w = ""
	for (i = 0; (k, part "/routes/" i "/hosts") in v; i++) {
		r = list(v[k, part "/routes/" i "/hosts"])
		if (v[k, part "/routes/" i "/paths"] != "") r = r " " list(v[k, part "/routes/" i "/paths"])
		if (v[k, part "/routes/" i "/methods"] != "") r = list(v[k, part "/routes/" i "/methods"]) " " r
		w = w (w == "" ? "" : "; ") r
	}
	return w
}
# dur: seconds as a lifetime: 7200 is 2 hours, 0 forever.
function dur(n,    u) {
	n += 0
	if (n == 0) return "forever"
	if (n % 2592000 == 0) { u = n / 2592000; return u (u == 1 ? " month" : " months") }
	if (n % 604800 == 0) { u = n / 604800; return u (u == 1 ? " week" : " weeks") }
	if (n % 86400 == 0) { u = n / 86400; return u (u == 1 ? " day" : " days") }
	if (n % 3600 == 0) { u = n / 3600; return u (u == 1 ? " hour" : " hours") }
	if (n % 60 == 0) { u = n / 60; return u (u == 1 ? " minute" : " minutes") }
	return n "s"
}
# within: a time to come, from now: "in 5m", "in 3h", "in 2d".
function within(s,    n) {
	n = epoch(s) - now
	if (n < 60) return "in a moment"
	if (n < 3600) return "in " int(n / 60) "m"
	if (n < 86400) return "in " int(n / 3600) "h"
	return "in " int(n / 86400) "d"
}
