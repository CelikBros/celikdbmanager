package mariadb

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"

	"github.com/go-sql-driver/mysql"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The methods of signing in that hand the password itself to the server.
//
// Two methods of MySQL do, beside mysql_clear_password (which the driver
// refuses everywhere: config, errCleartext):
//
//   - sha256_password ("SHA-256 Pluggable Authentication", MySQL 8.4): over
//     TLS the client sends the password in clear; without TLS it sends it
//     encrypted with the server's RSA public key, which it asks the server
//     for when none is configured.
//   - caching_sha2_password ("Caching SHA-2 Pluggable Authentication", MySQL
//     8.4; the exchanges in MySQL's "Connection Phase" protocol pages): the
//     client first sends a scramble of the password, and the server answers
//     fast_auth_success (3) when it holds the account's verifier in its
//     cache. Otherwise it answers perform_full_authentication (4), and the
//     client sends the password: in clear over a secure connection (TLS, the
//     Unix socket), or encrypted with the server's RSA key.
//
// A key the server names on a connection nobody checked is the key of
// whoever answers: a server standing in for the real one, or someone between,
// hands over its own key and decrypts what comes back; and inside TLS whose
// certificate was not verified the password in clear is read by whoever ended
// the TLS. The library, left to itself, does both (auth_sha256.go,
// auth_caching_sha2.go of go-sql-driver/mysql v1.11.0: it asks for the
// server's key and encrypts with whatever comes back, and sends the password
// in clear inside any TLS).
//
// So the driver holds the rule the PostgreSQL driver holds for its cleartext
// exchange (postgres/driver.go, protected): the password itself is handed to
// the server only on a protected connection, the Unix socket or TLS with the
// certificate verified. Elsewhere the sign-in is refused before the password
// leaves, with errPasswordExposed. The two methods are registered with the
// library under their names in the driver's own form (the library's registry,
// RegisterAuthPlugin, replaces its own), so every connection the library
// makes in this program follows them. What proves the password without
// handing it over is untouched: mysql_native_password, client_ed25519,
// parsec, and the scramble and fast path of caching_sha2_password.
//
// What it costs a MySQL 8 server reached neither through the socket nor over
// verified TLS (by MySQL's documentation; the lab has no MySQL): an account of
// caching_sha2_password, MySQL 8's default, signs in only while the server
// holds its verifier in the cache, which is filled by a sign-in over a secure
// connection and emptied by a restart, FLUSH PRIVILEGES or a change of the
// account; MySQL 8 makes itself a certificate that no authority signed, so
// the choice "encrypt" (not verified) is the common one there and is refused
// the same way. An account of sha256_password never signs in so. A server
// whose first packet names sha256_password as its default refuses every
// sign-in over TLS that was not verified, whatever the account's method.
func init() {
	mysql.RegisterAuthPlugin("sha256_password", func() mysql.AuthPlugin { return &sha256Method{} })
	mysql.RegisterAuthPlugin("caching_sha2_password", func() mysql.AuthPlugin { return &cachingSHA2Method{} })
}

// errPasswordExposed refuses a sign-in whose method would hand the password
// to a server nobody checked. Nothing of the password was sent.
var errPasswordExposed = &engine.Error{Code: engine.CodeTLS, Position: -1, Message: "the server asked for the password " +
	"itself (sha256_password, or the full sign-in of caching_sha2_password), and it was not sent: on a connection " +
	"that is neither the socket nor TLS with the server's certificate verified, the key it would be encrypted with, or " +
	"the TLS it would cross, may be a stand-in's. Connect with TLS and the certificate verified, or through the socket; " +
	"or give the account a method that checks the password without receiving it, such as mysql_native_password, " +
	"ed25519 or parsec"}

// protectedKey carries, in the context of a connection the checked connector
// asks for, whether the person chose a protected way: the socket, or TLS with
// the certificate verified (settings.protected).
type protectedKey struct{}

// handsOver reports whether the password itself may be handed to the server
// on the connection: the person chose a protected way, and the transport the
// library reports is that way. A connection made without the driver's
// connector (no value in ctx) is not protected.
func handsOver(ctx context.Context, auth *mysql.AuthContext) bool {
	chosen, _ := ctx.Value(protectedKey{}).(bool)
	return chosen && (auth.UnixSocket() || auth.TLS())
}

// sha256Method is sha256_password under the rule above. Over a protected TLS
// connection the password goes in clear, as the method asks; through the
// socket, where the method does not take the password in clear (MySQL
// counts only TLS as secure for it), encrypted with the key the local server
// sends; anywhere else nothing of it is sent.
type sha256Method struct{ awaitingKey bool }

func (m *sha256Method) InitAuth(ctx context.Context, seed []byte, auth *mysql.AuthContext) ([]byte, error) {
	m.awaitingKey = false
	if auth.TLS() {
		if !handsOver(ctx, auth) {
			return nil, errPasswordExposed
		}
		return append([]byte(auth.Password()), 0), nil
	}
	// Asking for the key gives nothing away. A server that names this
	// method only as its default in its first packet answers an account of
	// another method with a switch to it.
	m.awaitingKey = true
	return []byte{1}, nil
}

func (m *sha256Method) ContinuationAuth(ctx context.Context, packet, seed []byte, auth *mysql.AuthContext) ([]byte, error) {
	if !m.awaitingKey {
		return nil, mysql.ErrMalformPkt
	}
	m.awaitingKey = false
	if !handsOver(ctx, auth) {
		return nil, errPasswordExposed
	}
	return encryptWithKey(auth.Password(), seed, packet)
}

// cachingSHA2Method is caching_sha2_password under the rule above: the
// scramble and the fast path everywhere; the full sign-in, the password in
// clear, only on a protected connection (the socket and TLS are secure for
// this method, "Caching SHA-2 Pluggable Authentication"). It never asks for
// the server's key.
type cachingSHA2Method struct{ answered bool }

func (m *cachingSHA2Method) InitAuth(ctx context.Context, seed []byte, auth *mysql.AuthContext) ([]byte, error) {
	m.answered = false
	nonce, err := scrambleSeed(seed)
	if err != nil {
		return nil, err
	}
	if auth.Password() == "" {
		return []byte{}, nil
	}
	// XOR(SHA256(password), SHA256(SHA256(SHA256(password)), nonce))
	// ("Caching SHA-2 Pluggable Authentication", the scramble of the
	// protocol's "caching_sha2_password" exchange).
	first := sha256.Sum256([]byte(auth.Password()))
	second := sha256.Sum256(first[:])
	h := sha256.New()
	h.Write(second[:])
	h.Write(nonce)
	third := h.Sum(nil)
	out := make([]byte, len(first))
	for i := range first {
		out[i] = first[i] ^ third[i]
	}
	return out, nil
}

const (
	cachingFastAuthSuccess = 3 // fast_auth_success
	cachingFullAuth        = 4 // perform_full_authentication
)

func (m *cachingSHA2Method) ContinuationAuth(ctx context.Context, packet, seed []byte, auth *mysql.AuthContext) ([]byte, error) {
	if m.answered || len(packet) != 1 {
		return nil, mysql.ErrMalformPkt
	}
	m.answered = true
	switch packet[0] {
	case cachingFastAuthSuccess:
		// The server's OK follows.
		return nil, nil
	case cachingFullAuth:
		if !handsOver(ctx, auth) {
			return nil, errPasswordExposed
		}
		return append([]byte(auth.Password()), 0), nil
	}
	return nil, mysql.ErrMalformPkt
}

// scrambleSeed is the server's 20-byte nonce, sent with or without its end
// byte.
func scrambleSeed(seed []byte) ([]byte, error) {
	if len(seed) == 20 || len(seed) == 21 && seed[20] == 0 {
		return seed[:20], nil
	}
	return nil, mysql.ErrMalformPkt
}

// encryptWithKey encrypts the password and its end byte, each byte XORed with
// the nonce, under the RSA key the server sent as PEM, with OAEP padding
// ("SHA-256 Pluggable Authentication": RSA with OAEP over SHA-1, MySQL's
// RSA_PKCS1_OAEP_PADDING).
func encryptWithKey(password string, seed, packet []byte) ([]byte, error) {
	nonce, err := scrambleSeed(seed)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(packet)
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, mysql.ErrMalformPkt
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, mysql.ErrMalformPkt
	}
	key, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return nil, mysql.ErrMalformPkt
	}
	plain := append([]byte(password), 0)
	for i := range plain {
		plain[i] ^= nonce[i%len(nonce)]
	}
	out, err := rsa.EncryptOAEP(sha1.New(), rand.Reader, key, plain, nil)
	if err != nil {
		return nil, fmt.Errorf("the password could not be encrypted with the server's key: %w", err)
	}
	return out, nil
}
