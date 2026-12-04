package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
)

// The real program, after a real setup: a request whose sign-in cookie stands
// among twenty foreign ones, one with as many foreign cookies as a browser
// keeps for a host (180, each of 4096 bytes of name and value), and one whose
// head is filled with such cookies to the program's limit (1 MiB) are all
// signed in. A head over the limit is refused by the server before the program
// sees it.
func TestForeignCookiesUpToTheHeadLimitDoNotKeepThePersonOut(t *testing.T) {
	a, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: filepath.Join(t.TempDir(), "data"), KDF: &cheapKDF})
	if err != nil {
		t.Fatal(err)
	}
	serve(t, a)
	base := strings.TrimSuffix(a.URL(), "/")

	body, _ := json.Marshal(map[string]string{"setup_code": a.SetupCode(), "password": "a long enough password"})
	req, _ := http.NewRequest("POST", base+"/api/v1/setup", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CDM-Request", "1")
	req.Header.Set("Origin", base)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	var cookie string
	for _, c := range resp.Cookies() {
		if c.Name == standalone.SessionCookie {
			cookie = c.Value
		}
	}
	key := resp.Header.Get("X-CDM-Key")
	if resp.StatusCode != http.StatusNoContent || cookie == "" || key == "" {
		t.Fatalf("the setup: %d", resp.StatusCode)
	}

	foreign := func(i int) string {
		return standalone.SessionCookie + "=" + base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, "%032d", i))
	}
	valid := standalone.SessionCookie + "=" + cookie
	state := func(cookies []string) (int, bool) {
		t.Helper()
		req, _ := http.NewRequest("GET", base+"/api/v1/state", nil)
		req.Header.Set("Cookie", strings.Join(cookies, "; "))
		req.Header.Set("X-CDM-Key", key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		var st struct {
			SignedIn bool `json:"signed_in"`
		}
		_ = json.Unmarshal(data, &st)
		return resp.StatusCode, st.SignedIn
	}

	var around []string
	for i := range 20 {
		if i == 10 {
			around = append(around, valid)
		}
		around = append(around, foreign(i))
	}
	if status, in := state(around); status != http.StatusOK || !in {
		t.Fatalf("the valid cookie among twenty foreign ones: %d, signed in %v", status, in)
	}

	// Cookies as large as a browser keeps them: 4096 bytes of name and value.
	big := func(i int) string {
		return fmt.Sprintf("%s=%0*d", standalone.SessionCookie, 4096-len(standalone.SessionCookie), i)
	}
	var browser []string
	for i := range 179 {
		browser = append(browser, big(i))
	}
	browser = append(browser, valid)
	if status, in := state(browser); status != http.StatusOK || !in {
		t.Fatalf("the valid cookie last of %d as large as a browser keeps: %d, signed in %v", len(browser), status, in)
	}

	// The head as sent: the request line and Go's client's own headers take
	// less than 512 bytes; the cookies fill the rest up to the limit.
	var full []string
	size := 512 + len("Cookie: \r\n") + len(valid)
	for i := 0; size+len(big(i))+2 <= maxHeaderBytes; i++ {
		full = append(full, big(i))
		size += len(big(i)) + 2
	}
	full = append(full, valid)
	if status, in := state(full); status != http.StatusOK || !in {
		t.Fatalf("the valid cookie last of %d in a full head: %d, signed in %v", len(full), status, in)
	}
	t.Logf("a head of about %d bytes with %d sign-in cookies was signed in", size, len(full))

	over := append(full, full[:3]...)
	if status, _ := state(over); status != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("a head over the limit: %d", status)
	}
}

// The HTTP server's own messages (a recovered panic, an accept error) may
// quote what a request carried; they are written nowhere, never to the
// standard logger's standard error.
func TestTheServersOwnMessagesGoNowhere(t *testing.T) {
	a, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: filepath.Join(t.TempDir(), "data"), KDF: &cheapKDF})
	if err != nil {
		t.Fatal(err)
	}
	defer stopNow(t, a)
	if a.server.ErrorLog == nil || a.server.ErrorLog.Writer() != io.Discard {
		t.Fatal("the server's own messages are written somewhere")
	}
}
