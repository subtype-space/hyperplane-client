package config

import (
	"crypto/tls"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"
)

// Config holds runtime settings for hpc. Precedence for each setting
// is CLI flag > environment variable > hardcoded default.
type Config struct {
	// ServerURL is the base URL of the morgana-live control plane this
	// hpc reports to.
	ServerURL string

	// ClientID identifies this machine to the control plane. Defaults to
	// the OS hostname if not set.
	ClientID string

	// AuthToken is sent with outbound requests to authenticate this client.
	AuthToken string

	// TokenFile is where the token from pairing is saved.
	TokenFile string

	// JoinCode is the client_code from a join string (hpc setup hpj1...),
	// redeemed for a token when there is no saved token yet.
	JoinCode string

	// HeartbeatInterval controls how often hpc checks in.
	HeartbeatInterval time.Duration

	// Docker turns on the container list. Off by default.
	Docker bool

	// DockerSocket is the Docker API socket the container list comes from.
	DockerSocket string

	// Version of hpc that is being ran, so the hyperplane control plane can know
	Version string
}

// Load builds a Config from CLI flags and environment variables, applying
// sane defaults for anything unset. It parses flag.CommandLine (os.Args[1:]),
// so it must only be called once, from main.
func Load() Config {
	var cfg Config

	flag.StringVar(&cfg.ServerURL, "server-url", getEnv("HYPERPLANE_SERVER_URL", "http://localhost:3000"),
		"base URL of the control plane hpc reports to (env HYPERPLANE_SERVER_URL)")
	flag.StringVar(&cfg.ClientID, "client-id", getEnv("HYPERPLANE_CLIENT_ID", hostname()),
		"identifier for this machine (env HYPERPLANE_CLIENT_ID, defaults to hostname)")
	flag.StringVar(&cfg.AuthToken, "auth-token", os.Getenv("HYPERPLANE_AUTH_TOKEN"),
		"token to start with when there is no saved token file (env HYPERPLANE_AUTH_TOKEN)")
	cfg.JoinCode = os.Getenv("HYPERPLANE_JOIN")
	flag.StringVar(&cfg.TokenFile, "token-file", getEnv("HYPERPLANE_TOKEN_FILE", getEnv("STATE_DIRECTORY", ".")+"/token"),
		"where the paired token is saved (env HYPERPLANE_TOKEN_FILE)")
	flag.DurationVar(&cfg.HeartbeatInterval, "heartbeat-interval", getEnvDuration("HYPERPLANE_HEARTBEAT_INTERVAL", 30*time.Second),
		"how often hpc checks in with the control plane (env HYPERPLANE_HEARTBEAT_INTERVAL)")

	flag.BoolVar(&cfg.Docker, "docker", os.Getenv("HYPERPLANE_DOCKER") == "true",
		"also send the Docker container list, and let hyperplane read container logs (env HYPERPLANE_DOCKER=true)")
	flag.StringVar(&cfg.DockerSocket, "docker-socket", getEnv("HYPERPLANE_DOCKER_SOCKET", "/var/run/docker.sock"),
		"Docker API socket for the container list, with --docker (env HYPERPLANE_DOCKER_SOCKET)")

	insecure := flag.Bool("insecure", os.Getenv("HYPERPLANE_INSECURE") == "true",
		"skip TLS certificate checks, for testing only, like curl -k (env HYPERPLANE_INSECURE=true)")

	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "unknown command %q. Commands: setup, status. See hpc -h\n", flag.Arg(0))
		os.Exit(2)
	}

	// The token is only ever sent over https, even with --insecure, which
	// skips the certificate check but never allows plaintext.
	if err := CheckServerURL(cfg.ServerURL); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	// Go falls back to the system CAs when SSL_CERT_FILE can't be read, so the
	// real cause would only show up later as an "unknown authority" error.
	if path := os.Getenv("SSL_CERT_FILE"); path != "" {
		if f, err := os.Open(path); err != nil {
			fmt.Fprintf(os.Stderr, "cannot read SSL_CERT_FILE: %v\n"+
				"hpc does not run as root. Ensure the CA certificate file and its parent directories are accessible to the service.\n", err)
			os.Exit(2)
		} else {
			f.Close()
		}
	}
	if *insecure {
		fmt.Fprintln(os.Stderr, "WARNING: --insecure is set, the server certificate is not checked. Use SSL_CERT_FILE for a private CA instead.")
		http.DefaultTransport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	http.DefaultClient.CheckRedirect = NoRedirects

	return cfg
}

// CheckServerURL allows only https://, except http:// for localhost.
func CheckServerURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"))) {
		return fmt.Errorf("server-url must use https:// (http:// is only allowed for localhost): %q", s)
	}
	return nil
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "unknown-host"
	}
	return h
}

// NoRedirects stops a client from following redirects. The control plane API
// never redirects, and following one could send the token somewhere else,
// for example to http:// on the same host.
func NoRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}
