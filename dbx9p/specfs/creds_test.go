package specfs

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"dbx9p/p9"
)

// ctlRW writes line to the ctl at path and reads its answer back on the
// same open, as a client finds out what a verb did.
func (e *env) ctlRW(path, line string) (string, error) {
	e.t.Helper()
	fid, err := e.c.open(path, p9.ORDWR)
	if err != nil {
		e.t.Fatal(err)
	}
	defer e.c.clunk(fid)
	werr := e.c.write(fid, 0, line+"\n")
	got, _ := e.c.readAll(fid)
	return got, werr
}

// The inbox is what waits: approval-requests/ is listed with
// status=pending, so an answered request isn't in it, and polled.
func TestInboxIsPending(t *testing.T) {
	e := newEnv(t, Options{})
	e.replay()
	got, err := e.c.ls(proj + "/approval-requests")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"adoption-adr_1", "apiAccess-aar_1", "credential-sreq_both", "credential-sreq_use", "refresh-sref_1", "trust-htr_1"}
	var names []string
	for _, n := range got {
		if strings.Contains(n, "-") {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, want) {
		t.Errorf("inbox = %q, want %q", names, want)
	}
	if n := e.f.count("GET " + api + "/projects/P/approval-requests?status=pending"); n == 0 {
		t.Errorf("not listed with status=pending: %q", e.f.reqs)
	}
	e.f.mu.Lock()
	for _, r := range e.f.reqs {
		if r == "GET "+api+"/projects/P/approval-requests" {
			t.Error("listed unfiltered")
		}
	}
	e.f.mu.Unlock()
	if got := e.c.mustCat(proj + "/approval-requests/credential-sreq_both/credential/envName"); got != "GH_TOKEN\n" {
		t.Errorf("envName = %q", got)
	}
	// The listing's own json is the filtered one too.
	if j := e.c.mustCat(proj + "/approval-requests/json"); strings.Contains(j, "sreq_old") || !strings.Contains(j, "sreq_both") {
		t.Errorf("json = %s", j)
	}
	// Answered elsewhere, it goes from the inbox on the next listing.
	if _, err := e.ctlRW(proj+"/secret-requests/sreq_use/ctl", "deny"); err != nil {
		t.Fatal(err)
	}
	if err := e.c.echo(proj+"/approval-requests/ctl", "refresh\n"); err != nil {
		t.Fatal(err)
	}
	if ns, _ := e.c.ls(proj + "/approval-requests"); slices.Contains(ns, "credential-sreq_use") {
		t.Errorf("a denied request is still in the inbox: %q", ns)
	}
}

// Answering each kind of request sends the body its route takes: a
// decision for every part a credential request has, the secret a person
// names, the trust pin, and no body for a deny, dismiss or adoption.
func TestAnswerRequests(t *testing.T) {
	e := newEnv(t, Options{})
	e.replay()
	sr := proj + "/secret-requests/"
	for _, c := range []struct {
		path, line, key, body string
	}{
		{sr + "sreq_both/ctl", "approve secretId=sec_gh use.decision=approve use.as=add use.ttlSeconds=7200 delegate.decision=deny",
			"POST " + api + "/projects/P/secret-requests/sreq_both/approve",
			`{"delegate":{"decision":"deny"},"secretId":"sec_gh","use":{"as":"add","decision":"approve","ttlSeconds":7200}}`},
		{sr + "sreq_use/ctl", "approve secretId=sec_npm use.decision=approve use.as=replace use.scope=hosts use.ttlSeconds=0 use.replaces=bnd_9",
			"POST " + api + "/projects/P/secret-requests/sreq_use/approve",
			`{"secretId":"sec_npm","use":{"as":"replace","decision":"approve","replaces":"bnd_9","scope":"hosts","ttlSeconds":0}}`},
		{proj + "/trust-requests/htr_1/ctl", "approve pin.kind=ca pin.sha256=cc33 grantTTLSeconds=86400",
			"POST " + api + "/projects/P/trust-requests/htr_1/approve", `{"grantTTLSeconds":86400,"pin":{"kind":"ca","sha256":"cc33"}}`},
		{proj + "/secret-refresh-requests/sref_1/ctl", "dismiss", "POST " + api + "/projects/P/secret-refresh-requests/sref_1/dismiss", ""},
		{proj + "/adoption-requests/adr_1/ctl", "approve", "POST " + api + "/projects/P/adoption-requests/adr_1/approve", ""},
		{proj + "/api-access-requests/aar_1/ctl", "deny", "POST " + api + "/projects/P/api-access-requests/aar_1/deny", ""},
	} {
		if strings.Contains(c.path, "refresh-requests") {
			// No item GET: the entry is the listing's.
			if _, err := e.c.ls(proj + "/secret-refresh-requests"); err != nil {
				t.Fatal(err)
			}
		}
		got, err := e.ctlRW(c.path, c.line)
		if err != nil {
			t.Errorf("%s: %v (%q)", c.line, err, got)
			continue
		}
		if b := e.f.body(c.key); len(b) != 1 || b[0] != c.body {
			t.Errorf("%s: body %q, want %q", c.line, b, c.body)
		}
	}
	// A part left out is the server's to refuse, and the refusal reads
	// back from ctl.
	e.f.creds.mu.Lock()
	e.f.creds.req("credential", "sreq_both")["status"] = "pending"
	e.f.creds.mu.Unlock()
	got, err := e.ctlRW(sr+"sreq_both/ctl", "approve secretId=sec_gh use.decision=approve")
	if err == nil || got != "error: Unprocessable Entity: the delegate part needs a decision\n" {
		t.Errorf("a part left out: %v, read back %q", err, got)
	}
	// A bad decision is refused before anything is sent.
	n := e.f.count("POST")
	if _, err := e.ctlRW(sr+"sreq_both/ctl", "approve use.decision=maybe delegate.decision=deny"); err == nil || !strings.Contains(err.Error(), "not one of approve deny") {
		t.Errorf("a bad decision: %v", err)
	}
	if e.f.count("POST") != n {
		t.Error("a refused line was sent")
	}
}

// Managing secrets: a new one reads back its ID; a rotation writes only
// the value; a refresh answers its request; delete and revoke are ctl
// delete. A value is in the request alone: not in the tree, not in an
// answer, not in an error.
func TestSecrets(t *testing.T) {
	e := newEnv(t, Options{})
	e.replay()
	const val = "ghp_s3cr3tVALUEnotTObeSEEN"
	ss := proj + "/secrets"
	got, err := e.ctlRW(ss+"/ctl", "new name=disco-ui-test-x type=token 'value.token="+val+"' maxBindingTTLSeconds=3600 'routes=[{\"hosts\":[\"example.com\"]}]'")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "sec_new1\n") || strings.Contains(got, val) {
		t.Errorf("new read back %q", got)
	}
	want := `{"maxBindingTTLSeconds":3600,"name":"disco-ui-test-x","routes":[{"hosts":["example.com"]}],"type":"token","value":{"token":"` + val + `"}}`
	if b := e.f.body("POST " + api + "/projects/P/secrets"); len(b) != 1 || b[0] != want {
		t.Errorf("new body %q\nwant %q", b, want)
	}
	// Rotate: the merging PUT, the value alone.
	if _, err := e.ctlRW(ss+"/sec_new1/ctl", "patch 'value.token="+val+"2'"); err != nil {
		t.Fatal(err)
	}
	if b := e.f.body("PUT " + api + "/projects/P/secrets/sec_new1"); len(b) != 1 || b[0] != `{"value":{"token":"`+val+`2"}}` {
		t.Errorf("rotate body %q", b)
	}
	// Answer a refresh request with a value.
	if _, err := e.ctlRW(ss+"/sec_npm/ctl", "refresh 'value="+val+"3' via=entered requestId=sref_1"); err != nil {
		t.Fatal(err)
	}
	if b := e.f.body("POST " + api + "/projects/P/secrets/sec_npm/refresh"); len(b) != 1 || b[0] != `{"requestId":"sref_1","value":"`+val+`3","via":"entered"}` {
		t.Errorf("refresh body %q", b)
	}
	// Nothing the tree holds has the value.
	for _, p := range []string{ss + "/json", ss + "/sec_new1/json", ss + "/sec_new1/name", ss + "/ctl"} {
		if s, _ := e.c.cat(p); strings.Contains(s, val) {
			t.Errorf("%s holds the value: %s", p, s)
		}
	}
	// A refusal doesn't echo it either.
	got, err = e.ctlRW(ss+"/ctl", "new name=disco-ui-test-x type=token 'value.token="+val+"'")
	if err == nil || strings.Contains(err.Error(), val) || strings.Contains(got, val) {
		t.Errorf("a refused new: %v, %q", err, got)
	}
	got, err = e.ctlRW(ss+"/ctl", "new name=y type=bogus 'value.token="+val+"'")
	if err == nil || strings.Contains(err.Error(), val) || strings.Contains(got, val) {
		t.Errorf("a bad new: %v, %q", err, got)
	}
	// Bindings, and revoking one.
	if s := e.c.mustCat(proj + "/secret-bindings/bnd_1/targetId"); s != "S1\n" {
		t.Errorf("binding target %q", s)
	}
	if _, err := e.ctlRW(proj+"/secret-bindings/bnd_1/ctl", "delete"); err != nil {
		t.Fatal(err)
	}
	if n := e.f.count("DELETE " + api + "/projects/P/secret-bindings/bnd_1"); n != 1 {
		t.Errorf("%d binding DELETEs", n)
	}
	if _, err := e.ctlRW(ss+"/sec_new1/ctl", "delete"); err != nil {
		t.Fatal(err)
	}
	if n := e.f.count("DELETE " + api + "/projects/P/secrets/sec_new1"); n != 1 {
		t.Errorf("%d secret DELETEs", n)
	}
	// The listing is fetched again after a delete, in the background.
	e.eventually("the deleted secret to go", func() bool {
		ns, _ := e.c.ls(ss)
		return !slices.Contains(ns, "sec_new1")
	})
}

// TestServeFake serves the fake API on a unix socket for a person to point
// a dev dbx9p at (dbx9p -api unix://SOCK), so an app can be driven against
// it with no real data: DBX9P_FAKE_SOCK=/path/api.sock go test ./specfs
// -run TestServeFake -timeout 0. Every request is appended to
// $DBX9P_FAKE_LOG (METHOD PATH?QUERY, then its body), to check what was
// sent. It runs until the socket is removed. $DBX9P_FAKE_LATER (a
// duration) adds a trust request that long after it starts.
func TestServeFake(t *testing.T) {
	sock := os.Getenv("DBX9P_FAKE_SOCK")
	if sock == "" {
		t.Skip("DBX9P_FAKE_SOCK not set")
	}
	f := newFake(t)
	f.sse <- event("1", "S1", "sandbox.created", "running")
	f.sse <- event("2", "S2", "sandbox.created", "running")
	f.sse <- mark("2")
	_ = os.Remove(sock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var logf *os.File
	if p := os.Getenv("DBX9P_FAKE_LOG"); p != "" {
		if logf, err = os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
			t.Fatal(err)
		}
		defer logf.Close()
	}
	h := f.srv.Config.Handler
	hs := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if logf != nil && r.Method != http.MethodGet {
			b, _ := io.ReadAll(r.Body)
			fmt.Fprintf(logf, "%s %s?%s\n\t%s\n", r.Method, r.URL.Path, r.URL.RawQuery, b)
			r.Body = io.NopCloser(bytes.NewReader(b))
		}
		h.ServeHTTP(w, r)
	})}
	go func() { _ = hs.Serve(l) }()
	defer hs.Close()
	if d, err := time.ParseDuration(os.Getenv("DBX9P_FAKE_LATER")); err == nil {
		// A request arriving while a client watches.
		time.AfterFunc(d, func() {
			f.creds.mu.Lock()
			f.creds.inbox = append(f.creds.inbox, map[string]any{"kind": "trust", "trust": map[string]any{"id": "htr_late",
				"projectId": "P", "sandboxId": "S2", "requestedBy": "agent:S2", "status": "pending", "host": "late.example",
				"createdAt": time.Now().UTC().Format(time.RFC3339), "updatedAt": time.Now().UTC().Format(time.RFC3339)}})
			f.creds.mu.Unlock()
		})
	}
	for {
		if _, err := os.Stat(sock); err != nil {
			return
		}
		time.Sleep(time.Second)
	}
}

// A ctl answer reads back at the offset the write left the open at, as
// rc reads it ({echo verb >[1=0]; cat} <>ctl), as well as at 0.
func TestCtlReadBackAtTheOpensOffset(t *testing.T) {
	e := newEnv(t, Options{})
	e.replay()
	for _, line := range []string{"deny\n", "approve use.decision=approve 'justification=a line longer than its answer, by a good deal, so the answer is shorter than the offset the write leaves'\n"} {
		fid, err := e.c.open(proj+"/secret-requests/sreq_use/ctl", p9.ORDWR)
		if err != nil {
			t.Fatal(err)
		}
		werr := e.c.write(fid, 0, line)
		n := uint64(len(line))
		var got string
		for {
			b, err := e.c.read(fid, n, 64)
			if err != nil || len(b) == 0 {
				break
			}
			got += string(b)
			n += uint64(len(b))
		}
		e.c.clunk(fid)
		switch {
		case werr == nil && !strings.Contains(got, `"status":"denied"`) || strings.Count(got, `"id"`) > 1:
			t.Errorf("%q: read back at the offset %q", line, got)
		case werr != nil && got != "error: "+werr.Error()+"\n":
			t.Errorf("%q: error %v read back %q", line, werr, got)
		}
	}
}
