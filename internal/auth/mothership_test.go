package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/subtype-space/hyperplane-client/internal/config"
)

func TestPair(t *testing.T) {
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/hyperplane-clients/device/code":
			json.NewEncoder(w).Encode(ClientAuthResponse{ClientCode: "cc", UserCode: "BCDF-GHJK", ExpiresIn: 10, Interval: 1})
		case "/api/hyperplane-clients/device/token":
			if polls++; polls < 2 {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(TokenResponse{Error: "authorization_pending"})
				return
			}
			json.NewEncoder(w).Encode(TokenResponse{AccessToken: "tok"})
		}
	}))
	defer srv.Close()

	token, err := pairInstance(config.Config{ServerURL: srv.URL, ClientID: "vm1", TokenFile: t.TempDir() + "/token"})
	if err != nil || token != "tok" {
		t.Fatalf("got %q, %v", token, err)
	}
}

// A redirect could send the request (and later the token) somewhere else, so it is never followed.
func TestNoRedirect(t *testing.T) {
	followed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed = true
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()

	if _, err := getPairingCodesFromServer(srv.URL, "vm1"); err == nil || followed {
		t.Fatalf("redirect followed=%v, err=%v", followed, err)
	}
}

// An unreadable token file is an error, never a reason to pair again.
func TestTokenReadErrorDoesNotPair(t *testing.T) {
	dir := t.TempDir() // a directory where the file should be: reading it fails, and not with ErrNotExist
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("contacted the server at %s", r.URL.Path)
	}))
	defer srv.Close()
	if _, err := Token(config.Config{ServerURL: srv.URL, TokenFile: dir}); err == nil {
		t.Fatal("want an error")
	}
}

func TestTokenSaved(t *testing.T) {
	path := t.TempDir() + "/token"
	if err := os.WriteFile(path, []byte("saved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Token(config.Config{TokenFile: path, AuthToken: "env"}); err != nil || got != "saved" {
		t.Fatalf("got %q, %v", got, err)
	}
}

// An empty token file, for example from a failed copy, is no pairing.
func TestTokenEmptyFile(t *testing.T) {
	path := t.TempDir() + "/token"
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Token(config.Config{TokenFile: path, AuthToken: "env"}); err != nil || got != "env" {
		t.Fatalf("got %q, %v", got, err)
	}
}
