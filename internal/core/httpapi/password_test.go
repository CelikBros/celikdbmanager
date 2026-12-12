package httpapi

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// newPassword is the administrator password the tests change to.
const newPassword = "Another-Password-77"

// changePasswordBody is what the screens send to change the password.
func changePasswordBody(present, next string) map[string]string {
	return map[string]string{"password": present, "new_password": next}
}

// The password is changed from inside the sign-in: the present one is checked
// (403 wrong_password with the field "password" when it is wrong, and the
// sign-in goes on), the new one follows the setup's rules (422, the field
// "new_password"), and a change that succeeds answers 200 with the wrong
// passwords since the last right one. The sign-in goes on with its cookie and
// its open connection; the old password no longer signs in, the new one does.
func TestThePasswordIsChangedFromInsideTheSignIn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	e.secret(newPassword)
	id := e.connection()
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", nil)
	cookie := e.cookie

	var refused errorBody
	e.want(e.do("POST", "/api/v1/password", changePasswordBody("not the password", newPassword)), http.StatusForbidden, codeWrongPassword, &refused)
	if refused.Error.Field != "password" || refused.Error.Message != "the present password is wrong" {
		t.Fatalf("the wrong present password: %+v", refused.Error)
	}
	wrongAt := e.clock.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", nil)

	for _, c := range []struct {
		next, code, words string
	}{
		{"short-one", codePasswordTooShort, "the new password must be at least 12 characters long"},
		{strings.Repeat("x", 1025), codePasswordTooLong, "the new password must be at most 1024 bytes long"},
		{strings.Repeat("z", 20), codePasswordOneCharacter, "the new password is one character repeated"},
		{strings.Repeat("abab", 5), codePasswordFewCharacters, "the new password has fewer than 5 different characters"},
	} {
		var out errorBody
		e.want(e.do("POST", "/api/v1/password", changePasswordBody(adminPassword, c.next)), http.StatusUnprocessableEntity, c.code, &out)
		if out.Error.Field != "new_password" || !strings.HasPrefix(out.Error.Message, c.words) {
			t.Fatalf("%s: %+v", c.code, out.Error)
		}
	}

	var changed wrongPasswordsJSON
	e.want(e.do("POST", "/api/v1/password", changePasswordBody(adminPassword, newPassword)), http.StatusOK, "", &changed)
	if changed.WrongPasswords != 1 || changed.LastWrongPassword == nil || *changed.LastWrongPassword != wrongAt {
		t.Fatalf("the answer: %+v", changed)
	}
	if e.cookie != cookie {
		t.Fatal("the change set another cookie")
	}
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", nil)
	e.want(e.do("POST", "/api/v1/connections/"+id+"/close", nil), http.StatusNoContent, "", nil)
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", nil)

	e.want(e.do("POST", "/api/v1/sign-out", nil), http.StatusNoContent, "", nil)
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusUnauthorized, codeWrongPassword, nil)
	var signedIn wrongPasswordsJSON
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": newPassword}), http.StatusOK, "", &signedIn)
	if signedIn.WrongPasswords != 1 || signedIn.LastWrongPassword == nil {
		t.Fatalf("the sign-in's answer: %+v", signedIn)
	}
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", nil)
	var clean wrongPasswordsJSON
	e.want(e.do("POST", "/api/v1/password", changePasswordBody(newPassword, adminPassword)), http.StatusOK, "", &clean)
	if clean.WrongPasswords != 0 || clean.LastWrongPassword != nil {
		t.Fatalf("the answer after a right password: %+v", clean)
	}
}

// The change is a route of the signed-in, guarded as every other change is,
// counted against maxAttempts and bounded to a small body; a wrong present
// password counts as a sign-in's does, and the gap that follows holds the
// change too.
func TestThePasswordChangeIsGuardedAsASignIn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	e.secret(newPassword)
	if rt := e.srv.routeOf["POST /api/v1/password"]; rt.access != signedIn || !rt.attempt || rt.limit != smallBody || rt.large {
		t.Fatalf("the route: %+v", rt)
	}
	// From another site, or without the request header: refused.
	req := e.request("POST", "/api/v1/password", changePasswordBody(adminPassword, newPassword))
	req.Header.Set("Origin", "http://evil.example")
	e.want(e.send(req), http.StatusForbidden, codeForbidden, nil)
	req = e.request("POST", "/api/v1/password", changePasswordBody(adminPassword, newPassword))
	req.Header.Del("X-CDM-Request")
	e.want(e.send(req), http.StatusForbidden, codeForbidden, nil)
	// A body over 4 KiB.
	var refused errorBody
	e.want(e.do("POST", "/api/v1/password", `{"password":"`+strings.Repeat("x", 4<<10)+`"}`), http.StatusBadRequest, codeInvalidRequest, &refused)
	if !strings.Contains(refused.Error.Message, "4 KiB") {
		t.Fatalf("the message: %q", refused.Error.Message)
	}
	// While the attempts are all under way.
	for range maxAttempts {
		e.srv.attempts <- struct{}{}
	}
	e.want(e.do("POST", "/api/v1/password", changePasswordBody(adminPassword, newPassword)), http.StatusTooManyRequests, codeTooManyAttempts, nil)
	for range maxAttempts {
		<-e.srv.attempts
	}
	// Five wrong present passwords, then the right one waits its gap.
	for range 5 {
		e.want(e.do("POST", "/api/v1/password", changePasswordBody("not the password", newPassword)), http.StatusForbidden, codeWrongPassword, nil)
	}
	rec := e.do("POST", "/api/v1/password", changePasswordBody(adminPassword, newPassword))
	e.want(rec, http.StatusTooManyRequests, codeTooManyAttempts, &refused)
	if refused.Error.RetryAfter == nil || *refused.Error.RetryAfter != 3 || rec.Header().Get("Retry-After") != "3" {
		t.Fatalf("the wait: %s", rec.Body.String())
	}
	e.clock.Add(3 * time.Second)
	e.want(e.do("POST", "/api/v1/password", changePasswordBody(adminPassword, newPassword)), http.StatusOK, "", nil)
	// Without a sign-in.
	e.want(e.do("POST", "/api/v1/sign-out", nil), http.StatusNoContent, "", nil)
	e.want(e.do("POST", "/api/v1/password", changePasswordBody(newPassword, adminPassword)), http.StatusUnauthorized, codeSignInRequired, nil)
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": newPassword}), http.StatusOK, "", nil)
}

// The setup takes the new rules too, and names the field "password".
func TestTheSetupRefusesAPasswordOfFewCharacters(t *testing.T) {
	e := newEnv(t, nil)
	for _, c := range []struct{ password, code string }{
		{strings.Repeat("q", 16), codePasswordOneCharacter},
		{strings.Repeat("qwer", 4), codePasswordFewCharacters},
	} {
		var refused errorBody
		e.want(e.do("POST", "/api/v1/setup", map[string]string{"setup_code": e.setupCode, "password": c.password}),
			http.StatusUnprocessableEntity, c.code, &refused)
		if refused.Error.Field != "password" || !strings.HasPrefix(refused.Error.Message, "the password ") ||
			!strings.Contains(refused.Error.Message, "5 different characters") {
			t.Fatalf("%s: %+v", c.code, refused.Error)
		}
	}
	if e.auth.Store().IsSetUp() {
		t.Fatal("a refused password set the store up")
	}
	e.setUp()
}
