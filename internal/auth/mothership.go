package auth

// used for binding this hpc instance back to the main hyperplane control plane
// one instance of hyperplane per machine can only be binded to a single control plane (for now)
// no more than one instance of hpc should be running on a given VM or machine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/subtype-space/hyperplane-client/internal/config"
)

type ClientAuthResponse struct {
	ClientCode string `json:"client_code"` // identifier
	UserCode   string `json:"user_code"`   // what's displayed to the user
	ExpiresIn  int    `json:"expires_in"`
	Interval   int    `json:"interval"` // how often to poll for confirmation

}

type TokenResponse struct {
	AccessToken      string `json:"access_token"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

var errPending = errors.New("authorization_pending")

// use pointer
var httpClient = &http.Client{Timeout: 10 * time.Second, CheckRedirect: config.NoRedirects}

// Token returns the saved or configured token, pairing first if there is none.
// The saved file wins because rotation keeps it current.
func Token(cfg config.Config) (string, error) {
	b, err := os.ReadFile(cfg.TokenFile)
	if t := strings.TrimSpace(string(b)); err == nil && t != "" {
		fmt.Println("Existing pairing configuration found")
		return t, nil
	}
	// Only a missing or empty file means "not paired". Pairing again after,
	// for example, a permission error would orphan the existing pairing.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("reading token file: %w", err)
	}
	if cfg.AuthToken != "" {
		return cfg.AuthToken, nil
	}
	// The admin already approved a join string, so one poll gets the token.
	// If that fails, stop: never fall back to a pairing code nobody asked for.
	if cfg.JoinCode != "" {
		token, err := pollServerForToken(cfg.ServerURL, cfg.JoinCode)
		if err != nil {
			return "", fmt.Errorf("join string: %w. Make a new one on the Monitors page and run hpc setup with it", err)
		}
		fmt.Println("Paired with the join string")
		return token, SaveConfiguration(cfg.TokenFile, token)
	}
	return pairInstance(cfg)
}

func getPairingCodesFromServer(serverURL, clientID string) (ClientAuthResponse, error) {
	var res ClientAuthResponse
	status, err := postJSON(serverURL+"/api/hyperplane-clients/device/code", map[string]string{"client_id": clientID}, &res)
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("pairing request failed: %d", status)
	}
	return res, err
}

func pollServerForToken(serverURL, clientCode string) (string, error) {
	var res TokenResponse
	if _, err := postJSON(serverURL+"/api/hyperplane-clients/device/token", map[string]string{"client_code": clientCode}, &res); err != nil {
		return "", err
	}
	switch {
	case res.AccessToken != "":
		return res.AccessToken, nil
	case res.Error == "authorization_pending":
		return "", errPending
	case res.ErrorDescription != "":
		return "", errors.New(res.ErrorDescription)
	default:
		return "", fmt.Errorf("pairing failed: %s", res.Error)
	}
}

// Write then rename, so a crash never leaves a half-written token behind.
func SaveConfiguration(path, token string) error {
	if err := os.WriteFile(path+".tmp", []byte(token), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func pairInstance(cfg config.Config) (string, error) {
	res, err := getPairingCodesFromServer(cfg.ServerURL, cfg.ClientID)
	if err != nil {
		return "", err
	}
	fmt.Println("========================================================================================")
	fmt.Println("")
	fmt.Println("= Return to hyperplane and enter the code below to pair this instance with the server. =")
	fmt.Printf("\t1) Go to %s/monitors\n", strings.TrimRight(cfg.ServerURL, "/"))
	fmt.Printf("\t2) Enter the code: %s\n", res.UserCode)
	fmt.Println("")
	fmt.Printf("Waiting for hyperplane to confirm pairing... (expires in %d seconds)\n", res.ExpiresIn)
	fmt.Println("========================================================================================")

	ticker := time.NewTicker(time.Duration(res.Interval) * time.Second)
	defer ticker.Stop()

	for {
		<-ticker.C
		token, err := pollServerForToken(cfg.ServerURL, res.ClientCode)
		if errors.Is(err, errPending) {
			continue
		}
		if err != nil {
			return "", err
		}
		return token, SaveConfiguration(cfg.TokenFile, token) // pairing done
	}
}

func postJSON(url string, in, out any) (int, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	res, err := httpClient.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	return res.StatusCode, json.NewDecoder(res.Body).Decode(out)
}
