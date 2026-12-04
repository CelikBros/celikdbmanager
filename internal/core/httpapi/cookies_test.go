package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
)

// overTCP sends a request with exactly the cookies given, in that order, in one
// Cookie header, as a browser does, through a real connection.
func (e *env) overTCP(addr, method, path, pageKey string, cookies []string) (int, string) {
	e.t.Helper()
	var body io.Reader
	if method != http.MethodGet {
		body = strings.NewReader("{}")
	}
	req, err := http.NewRequest(method, "http://"+addr+path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CDM-Request", "1")
	}
	if pageKey != "" {
		req.Header.Set(PageKeyHeader, pageKey)
	}
	parts := make([]string, len(cookies))
	for i, c := range cookies {
		parts[i] = standalone.SessionCookie + "=" + c
	}
	if len(parts) > 0 {
		req.Header.Set("Cookie", strings.Join(parts, "; "))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

// The reviewer's case: a page on another port of the same host name set a
// second sign-in cookie (with Path=/api, so the browser sends it first), and
// every request was refused until the cookies were cleared. The request is now
// accepted when any of its sign-in cookies names the sign-in its page key
// names, wherever that cookie stands.
func TestACookieFromAnotherPortDoesNotKeepThePersonOut(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	addr := e.serveOverTCP(10 * time.Second)
	foreign := []string{"set-by-another-port", "x", strings.Repeat("A", 43)}
	cases := map[string][]string{
		"alone":                {e.cookie},
		"second":               {foreign[0], e.cookie},
		"first":                {e.cookie, foreign[0]},
		"between two others":   {foreign[0], e.cookie, foreign[1]},
		"last of eight":        {foreign[0], foreign[1], foreign[2], "a", "b", "c", "d", e.cookie},
		"beside an empty one":  {"", e.cookie},
		"twice, the same one":  {e.cookie, e.cookie},
		"a well-formed forger": {foreign[2], e.cookie},
	}
	for name, cookies := range cases {
		if status, body := e.overTCP(addr, "GET", "/api/v1/connections", e.pageKey, cookies); status != http.StatusOK {
			t.Errorf("the sign-in cookie %s: %d %s", name, status, body)
		}
		var st stateJSON
		_, body := e.overTCP(addr, "GET", "/api/v1/state", e.pageKey, cookies)
		if err := json.Unmarshal([]byte(body), &st); err != nil || !st.SignedIn {
			t.Errorf("the state with the sign-in cookie %s: %s", name, body)
		}
	}
	// Without the right cookie, or without the page key, nothing is signed in.
	for name, c := range map[string]struct {
		key     string
		cookies []string
	}{
		"only foreign cookies":       {e.pageKey, foreign},
		"no page key":                {"", []string{foreign[0], e.cookie}},
		"a wrong page key":           {strings.Repeat("B", 43), []string{foreign[0], e.cookie}},
		"the page key as the cookie": {e.pageKey, []string{e.pageKey}},
	} {
		if status, _ := e.overTCP(addr, "GET", "/api/v1/connections", c.key, c.cookies); status != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, status)
		}
	}
}

// foreignCookies returns n sign-in cookie values another port might set, each
// shaped like a real one (43 characters of base64), so that each costs the
// whole check.
func foreignCookies(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%032d", i)))
	}
	return out
}

// fillHead returns as many foreign sign-in cookies as fit, with the valid one
// last, in a request head of at most limit bytes besides the request line
// and the other headers (allowance).
func fillHead(valid string, limit, allowance int) []string {
	per := len(standalone.SessionCookie) + 1 + 43 + 2
	n := (limit - allowance - len("Cookie: \r\n")) / per
	return append(foreignCookies(n-1), valid)
}

// The second review's case: there is no cap on the sign-in cookies. Twenty
// foreign ones around the valid one, and a head filled to the program's limit
// (64 KiB) with foreign ones and the valid one last, are both accepted, and the
// state says signed in.
func TestManyForeignCookiesDoNotKeepThePersonOut(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	addr := e.serveOverTCP(10 * time.Second)
	foreign := foreignCookies(20)
	around := append(append(append([]string{}, foreign[:10]...), e.cookie), foreign[10:]...)
	full := fillHead(e.cookie, 64<<10, 1024)
	if len(full) < 1000 {
		t.Fatalf("only %d cookies fill the head", len(full))
	}
	for name, cookies := range map[string][]string{"twenty around it": around, "a full head": full} {
		if status, body := e.overTCP(addr, "GET", "/api/v1/connections", e.pageKey, cookies); status != http.StatusOK {
			t.Errorf("%s (%d cookies): %d %s", name, len(cookies), status, body)
		}
		var st stateJSON
		_, body := e.overTCP(addr, "GET", "/api/v1/state", e.pageKey, cookies)
		if err := json.Unmarshal([]byte(body), &st); err != nil || !st.SignedIn {
			t.Errorf("the state with %s: %s", name, body)
		}
		// The same cookies with the valid one taken out sign nothing in.
		var without []string
		for _, c := range cookies {
			if c != e.cookie {
				without = append(without, c)
			}
		}
		if status, _ := e.overTCP(addr, "GET", "/api/v1/connections", e.pageKey, without); status != http.StatusUnauthorized {
			t.Errorf("%s without the valid one: %d", name, status)
		}
	}
}

// A head full of foreign sign-in cookies is cheap to look through: no key
// derivation, and nothing allocated for each cookie beyond what Go's own cookie
// parsing makes. The figures are stated in the test's output.
func TestAHeadFullOfForeignCookiesIsCheap(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	cookies := fillHead(e.cookie, 64<<10, 1024)
	parts := make([]string, len(cookies))
	for i, c := range cookies {
		parts[i] = standalone.SessionCookie + "=" + c
	}
	req := e.request("GET", "/api/v1/state", nil)
	req.Header.Set("Cookie", strings.Join(parts, "; "))
	req.Header.Set(PageKeyHeader, e.pageKey)
	if e.srv.session(req) == nil {
		t.Fatal("the valid cookie, last of a full head, was not found")
	}
	// What Go's own parsing costs, to tell it apart from the program's.
	parseAllocs := testing.AllocsPerRun(20, func() { _ = req.CookiesNamed(standalone.SessionCookie) })
	allocs := testing.AllocsPerRun(20, func() { _ = e.srv.session(req) })
	const runs = 50
	start := time.Now()
	for range runs {
		_ = e.srv.session(req)
	}
	each := time.Since(start) / runs
	t.Logf("%d sign-in cookies (%d bytes): %v and %.0f allocations a request, of which %.0f are Go's cookie parsing",
		len(cookies), len(req.Header.Get("Cookie")), each, allocs, parseAllocs)
	if extra := allocs - parseAllocs; extra > 8 {
		t.Errorf("looking through %d cookies allocates %.0f times beyond the parsing", len(cookies), extra)
	}
	if each > 20*time.Millisecond {
		t.Errorf("looking through %d cookies takes %v", len(cookies), each)
	}
}

// Two sign-ins' cookies at once: the older sign-in has ended (one browser is
// signed in at a time), so its cookie and page key let nothing in, wherever
// its cookie stands; the live one's page key picks the live one's cookie, and
// the presence report extends the live sign-in only.
func TestOfTwoSignInsCookiesThePageKeyPicksItsOwn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	oldCookie, oldKey := e.cookie, e.pageKey
	oldSession := e.auth.Current()
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
	newCookie, newKey := e.cookie, e.pageKey
	addr := e.serveOverTCP(10 * time.Second)
	if newCookie == oldCookie || newKey == oldKey || !oldSession.Ended() {
		t.Fatal("the second sign-in did not replace the first")
	}
	for _, order := range [][]string{{oldCookie, newCookie}, {newCookie, oldCookie}} {
		if status, _ := e.overTCP(addr, "GET", "/api/v1/connections", oldKey, order); status != http.StatusUnauthorized {
			t.Errorf("the ended sign-in's page key with %d cookies: %d", len(order), status)
		}
		if status, body := e.overTCP(addr, "GET", "/api/v1/connections", newKey, order); status != http.StatusOK {
			t.Errorf("the live sign-in's page key: %d %s", status, body)
		}
	}
	live := e.auth.Current()
	e.clock.Add(10 * time.Minute)
	if status, _ := e.overTCP(addr, "POST", "/api/v1/presence", oldKey, []string{oldCookie, newCookie}); status != http.StatusUnauthorized {
		t.Fatalf("a presence report under the ended sign-in: %d", status)
	}
	if left := e.auth.Remaining(live); left != 5*time.Minute {
		t.Fatalf("a refused presence report touched the live sign-in: %v left", left)
	}
	if status, _ := e.overTCP(addr, "POST", "/api/v1/presence", newKey, []string{oldCookie, newCookie}); status != http.StatusNoContent {
		t.Fatalf("the presence report: %d", status)
	}
	if left := e.auth.Remaining(live); left != standalone.IdleLimit {
		t.Fatalf("the presence report did not extend the live sign-in: %v left", left)
	}
	if e.auth.Remaining(oldSession) != 0 {
		t.Fatal("the ended sign-in came back")
	}
}

// With one loopback address held, the Host "localhost" is refused like any
// other name, and the refusal names the literal address to open.
func TestWithOneAddressHeldOnlyThatAddressIsAccepted(t *testing.T) {
	for _, c := range []struct {
		hosts    []string
		accepted []string
		refused  []string
		open     string
	}{
		{nil, []string{"127.0.0.1", "[::1]", "localhost", "LOCALHOST"}, []string{"127.0.0.2", "localhost.", "[::ffff:127.0.0.1]"},
			"this program answers only to 127.0.0.1, [::1] or localhost on port 8480; open http://127.0.0.1:8480/"},
		{[]string{"127.0.0.1"}, []string{"127.0.0.1"}, []string{"localhost", "LocalHost", "[::1]"},
			"this program answers only to 127.0.0.1 on port 8480; open http://127.0.0.1:8480/"},
		{[]string{"::1"}, []string{"[::1]"}, []string{"localhost", "127.0.0.1"},
			"this program answers only to [::1] on port 8480; open http://[::1]:8480/"},
	} {
		e := newEnv(t, nil)
		e.srv.hosts = c.hosts
		if len(c.hosts) == 0 {
			e.srv.hosts = New(Options{}).hosts
		}
		for _, h := range c.accepted {
			req := e.request("GET", "/api/v1/state", nil)
			req.Host = h + ":" + port
			if rec := e.send(req); rec.Code != http.StatusOK {
				t.Errorf("hosts %v: %s refused", c.hosts, h)
			}
		}
		for _, h := range c.refused {
			req := e.request("GET", "/api/v1/state", nil)
			req.Host = h + ":" + port
			rec := e.send(req)
			var out errorBody
			e.want(rec, http.StatusMisdirectedRequest, codeWrongHost, &out)
			if out.Error.Message != c.open {
				t.Errorf("hosts %v, %s: %q", c.hosts, h, out.Error.Message)
			}
		}
	}
}
