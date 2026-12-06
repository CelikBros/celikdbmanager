package app

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/control"
)

// signInTests names the tests that run the panel way in memory with the
// sign-in at registration as the program wires it.
var signInTests = map[string]bool{}

func signInAtRegistration(t *testing.T) bool { return signInTests[t.Name()] }

// The program wires the sign-in at registration: a registration whose
// database cannot be reached registers nothing and says so with its code.
func TestARegistrationSignsInBeforeItIsAnswered(t *testing.T) {
	signInTests[t.Name()] = true
	r := runPanelInMemory(t)
	reg := panelRegistration(newBindingText(t), "ada")
	reg["values"].(map[string]string)["port"] = "1"
	reg["values"].(map[string]string)["tls"] = "off"
	status, body := r.control(control.PathRegister, reg)
	code, _ := body["error"].(map[string]any)["code"].(string)
	if status != http.StatusBadGateway || code != control.CodeUnreachable {
		t.Fatalf("%d %v", status, body)
	}
	if n := r.a.reg.About().Signins; n != 0 {
		t.Fatalf("%d sign-ins registered", n)
	}
	var said bytes.Buffer
	r.a.Announce(&said)
	if !strings.Contains(said.String(), "bounds: 2 answers that may be large at once, 32 connections to the HTTP socket") {
		t.Fatalf("announced %q", said.String())
	}
}
