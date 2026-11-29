// Package setup is "hpc setup": it writes the settings and the systemd
// override, moves an install.sh installation over to the package, and
// (re)starts the service. It runs as root. The service itself does not.
package setup

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/subtype-space/hyperplane-client/internal/config"
)

const (
	unit      = "hyperplane-client"
	envFile   = "/etc/hyperplane-client/env"
	dropinDir = "/etc/systemd/system/hyperplane-client.service.d"
	override  = dropinDir + "/setup.conf"
	oldDropin = dropinDir + "/rootless-docker.conf"
	oldUnit   = "/etc/systemd/system/hyperplane-client.service"
	tokenFile = "/var/lib/hyperplane-client/token"
	// Installed by the package, not by hpc setup
	packagedUnit = "/usr/lib/systemd/system/hyperplane-client.service"
)

// Flag name -> env file key
var keys = map[string]string{
	"server-url":         "HYPERPLANE_SERVER_URL",
	"client-id":          "HYPERPLANE_CLIENT_ID",
	"heartbeat-interval": "HYPERPLANE_HEARTBEAT_INTERVAL",
	"docker-socket":      "HYPERPLANE_DOCKER_SOCKET",
	"ssl-cert-file":      "SSL_CERT_FILE",
	"insecure":           "HYPERPLANE_INSECURE",
}

func Run(args []string) error {
	changes, err := parseArgs(args)
	if err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("hpc setup changes system files. Run it with sudo")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("systemd not found. Without it, run hpc directly: hpc --server-url URL")
	}

	// Everything is checked before any file changes.
	if _, err := os.Stat(packagedUnit); err != nil {
		return fmt.Errorf("%s is missing. hpc setup configures the service that the hyperplane-client package installs.\n"+
			"Install the package first, or run hpc in the foreground: hpc --server-url URL", packagedUnit)
	}
	lines, err := readLines(envFile)
	if err != nil {
		return err
	}
	lines = merge(lines, changes)
	if err := checkLines(lines); err != nil {
		return err
	}
	env := parseEnv(lines)
	if err := validate(env); err != nil {
		return err
	}
	ovr, err := overrideFor(env["HYPERPLANE_DOCKER_SOCKET"])
	if err != nil {
		return err
	}
	old, err := oldFiles()
	if err != nil {
		return err
	}

	if err := removeOld(old); err != nil {
		return err
	}
	if len(changes) > 0 {
		if err := writeFile(envFile, strings.Join(lines, "\n")+"\n", 0o600); err != nil {
			return err
		}
		fmt.Println("Wrote", envFile)
	}
	if err := writeOverride(ovr); err != nil {
		return err
	}
	if err := placeState(!strings.Contains(ovr, "DynamicUser=no")); err != nil {
		return err
	}

	started := time.Now().Format("2006-01-02 15:04:05")
	for _, c := range [][]string{{"daemon-reload"}, {"enable", unit}, {"restart", unit}} {
		if out, err := exec.Command("systemctl", c...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %v\n%s", strings.Join(c, " "), err, out)
		}
	}
	return showPairing(started)
}

func parseArgs(args []string) (map[string]string, error) {
	f := flag.NewFlagSet("hpc setup", flag.ContinueOnError)
	f.Usage = func() {
		fmt.Fprint(f.Output(), `Usage: sudo hpc setup [options] [SERVER_URL]

Configures the hyperplane-client service that the package installed. It does
not install the service. It writes settings to `+envFile+`, sets up
Docker access, enables and (re)starts the service, and shows the pairing code.
Run it again to change settings. It keeps the settings you do not give and
the existing pairing. An empty value (--client-id "") removes a setting.

SERVER_URL is your hyperplane URL. Without a protocol, https:// is used.

Options:
`)
		f.PrintDefaults()
	}
	f.String("server-url", "", "same as SERVER_URL")
	f.String("client-id", "", "name of this machine (default: hostname)")
	f.String("heartbeat-interval", "", "how often hpc checks in, e.g. 30s")
	f.String("docker-socket", "", "Docker socket (default: /var/run/docker.sock)")
	f.String("ssl-cert-file", "", "CA certificate for a private or self-signed CA")
	f.Bool("insecure", false, "skip TLS certificate checks (testing only, use --ssl-cert-file instead)")

	// Flags may come before or after the URL
	var url string
	for rest := args; ; {
		if err := f.Parse(rest); err != nil {
			return nil, err
		}
		if f.NArg() == 0 {
			break
		}
		if url != "" {
			return nil, fmt.Errorf("unexpected argument %q", f.Arg(0))
		}
		url, rest = f.Arg(0), f.Args()[1:]
	}

	changes := map[string]string{}
	f.Visit(func(fl *flag.Flag) { changes[keys[fl.Name]] = fl.Value.String() })
	if url != "" {
		changes["HYPERPLANE_SERVER_URL"] = url
	}
	if u, ok := changes["HYPERPLANE_SERVER_URL"]; ok && u != "" {
		changes["HYPERPLANE_SERVER_URL"] = normalizeURL(u)
	}
	return changes, nil
}

// Add https:// if no protocol is given (http:// and the dev port for localhost)
func normalizeURL(u string) string {
	u = strings.TrimRight(u, "/")
	switch {
	case strings.HasPrefix(u, "http://"), strings.HasPrefix(u, "https://"):
		return u
	case u == "localhost", u == "127.0.0.1":
		return "http://" + u + ":3000"
	case strings.HasPrefix(u, "localhost:"), strings.HasPrefix(u, "127.0.0.1:"):
		return "http://" + u
	}
	return "https://" + u
}

// checkLines rejects lines that systemd would read differently from setup:
// a trailing backslash joins the next line, even in a comment.
func checkLines(lines []string) error {
	for i, l := range lines {
		if strings.HasSuffix(l, `\`) {
			return fmt.Errorf("%s line %d ends with a backslash, which joins it with the next line. Remove it", envFile, i+1)
		}
	}
	return nil
}

// plainValue rejects what systemd's EnvironmentFile parser would not take
// literally: line breaks and other control characters (a newline would add
// another setting), quotes, backslashes and space at either end.
func plainValue(k, v string) error {
	if strings.ContainsAny(v, "\"'\\") || strings.TrimSpace(v) != v || strings.IndexFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return fmt.Errorf("%s has a line break, control character, quote, backslash or space at either end: %q", k, v)
	}
	return nil
}

func validate(env map[string]string) error {
	for _, k := range keys {
		if err := plainValue(k, env[k]); err != nil {
			return err
		}
	}
	u := env["HYPERPLANE_SERVER_URL"]
	if u == "" {
		return errors.New("no server URL. Give it: sudo hpc setup https://hyperplane.example.com")
	}
	if err := config.CheckServerURL(u); err != nil {
		return err
	}
	if v := env["HYPERPLANE_HEARTBEAT_INTERVAL"]; v != "" {
		if d, err := time.ParseDuration(v); err != nil || d < time.Second {
			return fmt.Errorf("heartbeat-interval must be a duration of at least 1s, e.g. 30s: %q", v)
		}
	}
	if v := env["HYPERPLANE_DOCKER_SOCKET"]; v != "" && !filepath.IsAbs(v) {
		return fmt.Errorf("docker-socket must be an absolute path: %q", v)
	}
	if v := env["SSL_CERT_FILE"]; v != "" {
		b, err := os.ReadFile(v)
		if err != nil {
			return fmt.Errorf("ssl-cert-file: %w", err)
		}
		if !x509.NewCertPool().AppendCertsFromPEM(b) {
			return fmt.Errorf("ssl-cert-file: %s has no PEM certificate", v)
		}
	}
	if v := env["HYPERPLANE_INSECURE"]; v != "" && v != "true" && v != "false" {
		return fmt.Errorf("HYPERPLANE_INSECURE must be true or false: %q", v)
	}
	return nil
}

func readLines(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n"), nil
}

// merge replaces each changed key in place and appends new ones. Comments
// and keys that are not changed stay as they are. An empty value removes the key.
func merge(lines []string, changes map[string]string) []string {
	var out []string
	done := map[string]bool{}
	for _, l := range lines {
		k, _, ok := strings.Cut(l, "=")
		k = strings.TrimSpace(k)
		v, changed := changes[k]
		if !ok || !changed {
			out = append(out, l)
			continue
		}
		if v != "" && !done[k] {
			out = append(out, k+"="+v)
		}
		done[k] = true
	}
	for _, k := range orderedKeys(changes) {
		if !done[k] && changes[k] != "" {
			out = append(out, k+"="+changes[k])
		}
	}
	return out
}

// orderedKeys keeps new lines in the order of the options, not map order.
func orderedKeys(m map[string]string) []string {
	var ks []string
	for _, name := range []string{"server-url", "client-id", "heartbeat-interval", "docker-socket", "ssl-cert-file", "insecure"} {
		if _, ok := m[keys[name]]; ok {
			ks = append(ks, keys[name])
		}
	}
	return ks
}

func parseEnv(lines []string) map[string]string {
	env := map[string]string{}
	for _, l := range lines {
		if k, v, ok := strings.Cut(l, "="); ok && !strings.HasPrefix(strings.TrimSpace(k), "#") {
			env[strings.TrimSpace(k)] = v
		}
	}
	return env
}

var rootlessSocket = regexp.MustCompile(`^/run/user/([0-9]+)/`)

// overrideFor returns the systemd override for this socket: the docker
// group for a rootful socket, or the socket's user for a rootless one.
func overrideFor(socket string) (string, error) {
	m := rootlessSocket.FindStringSubmatch(socket)
	if m == nil {
		if exec.Command("getent", "group", "docker").Run() != nil {
			return "", nil // no Docker on this machine: systemd refuses a group that does not exist
		}
		return "# Written by hpc setup. Run hpc setup again instead of editing this file.\n" +
			"# The docker group is for the container list. It is root-equivalent.\n" +
			"[Service]\nSupplementaryGroups=docker\n", nil
	}
	uid := m[1]
	out, err := exec.Command("id", "-nu", uid).Output()
	name := strings.TrimSpace(string(out))
	if err != nil || name == "" || uid == "0" {
		return "", fmt.Errorf("%s: uid %s is not a regular user on this machine", socket, uid)
	}
	if fi, err := os.Stat(socket); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && fmt.Sprint(st.Uid) != uid {
			return "", fmt.Errorf("%s is not owned by %s (uid %s)", socket, name, uid)
		}
	}
	// The user's own groups always apply. The docker group would give hpc rootful Docker too.
	groups, _ := exec.Command("id", "-nG", name).Output()
	for _, g := range strings.Fields(string(groups)) {
		if g == "docker" {
			return "", fmt.Errorf("%s is in the docker group, so running hpc as %s would also give it rootful Docker.\n"+
				"Remove %s from that group, or use the rootful socket instead", name, name, name)
		}
	}
	// Without lingering, /run/user/<uid> exists only while the user is logged in.
	if _, err := os.Stat("/var/lib/systemd/linger/" + name); err != nil {
		return "", fmt.Errorf("rootless Docker needs lingering for %s, so its runtime directory exists from boot.\n"+
			"Run: loginctl enable-linger %s   (then run hpc setup again)", name, name)
	}
	if _, err := os.Stat(socket); err != nil {
		fmt.Printf("Note: %s does not exist yet. hpc sends no container list until rootless Docker is running.\n", socket)
	}
	fmt.Printf("Rootless Docker: hpc runs as %s (groups: %s)\n", name, strings.TrimSpace(string(groups)))
	return fmt.Sprintf(`# Written by hpc setup for the rootless Docker socket %s
# Run hpc setup again instead of editing this file.
# user@ (started at boot by lingering) creates /run/user/%s first.
[Unit]
Wants=user@%s.service
After=user@%s.service
[Service]
DynamicUser=no
User=%s
SupplementaryGroups=
ProtectHome=tmpfs
BindPaths=/run/user/%s
`, socket, uid, uid, uid, name, uid), nil
}

func writeOverride(text string) error {
	if text == "" {
		if err := os.Remove(override); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeFile(override, text, 0o644)
}

// sha256 of each unit file install.sh ever installed (every version of
// deploy/systemd/hyperplane-client.service before the package), with the
// SupplementaryGroups= line it rewrote cleared. Any other content is a unit
// an administrator changed, and hpc setup does not delete it.
var oldUnitSums = map[string]bool{
	"48b4fb3850de7370a6ed663256ba324a24232551714b37e5246d211736409686": true, // 90c3e1b
	"e70bacdfe8692ba908dc5b022d32e174fe6907fcaf8aebf9d84445ff5ab33ff2": true, // bae9e01
	"b631189fa8c2fa817c34253e1d18af58cc5bd34c0ceeefd731a2b667f4e85f9f": true, // 78caea5
	"b52824401dd5dc135db4270525fb89f2e553c6424215ac7a89de781cef57ffb7": true, // d8476ad
	"735723859c64ef8c405f5f4a49a644017e4a9f3b081b01ecdd4146deb87c7ea0": true, // fa99e3e
}

var (
	groupsLine = regexp.MustCompile(`(?m)^SupplementaryGroups=.*$`)
	execStart  = regexp.MustCompile(`(?m)^ExecStart=(/usr/local/bin/(hpc|hyperplane-client))$`)
	// Both versions of the rootless drop-in install.sh wrote, exactly
	oldDropinRe = regexp.MustCompile(`\A# Written by install\.sh for the rootless Docker socket /run/user/\d+/.*\n` +
		`(# user@ \(started at boot by lingering\) creates /run/user/\d+ first\.\n\[Unit\]\nWants=user@\d+\.service\nAfter=user@\d+\.service\n)?` +
		`\[Service\]\nDynamicUser=no\nUser=[^\n]+\nSupplementaryGroups=\nProtectHome=tmpfs\nBindPaths=-?/run/user/\d+\n\z`)
)

// oldInstallerBinary returns the binary path if unit is exactly one that
// install.sh wrote, else "".
func oldInstallerBinary(unit string) string {
	sum := sha256.Sum256([]byte(groupsLine.ReplaceAllString(unit, "SupplementaryGroups=")))
	m := execStart.FindStringSubmatch(unit)
	if m == nil || !oldUnitSums[hex.EncodeToString(sum[:])] {
		return ""
	}
	return m[1]
}

// oldFiles returns the install.sh files that would shadow the package or
// its override. It changes nothing. A file that was changed after install.sh
// wrote it stops setup, with steps to move it by hand.
func oldFiles() ([]string, error) {
	var files []string
	b, err := os.ReadFile(oldUnit)
	switch {
	case err == nil:
		bin := oldInstallerBinary(string(b))
		if bin == "" {
			return nil, fmt.Errorf(`%[1]s overrides the packaged unit, and install.sh did not write it as it is now.
hpc setup does not remove a changed unit. To move to the package:
  1. Move your own changes into an override:  sudo systemctl edit %[2]s
  2. Remove the old unit and binary:          sudo systemctl disable %[2]s && sudo rm %[1]s /usr/local/bin/hpc
  3. Run setup again:                         sudo /usr/bin/hpc setup`, oldUnit, unit)
		}
		files = append(files, oldUnit, bin)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	default:
		if _, err := os.Stat("/usr/local/bin/hpc"); err == nil {
			fmt.Println("Note: /usr/local/bin/hpc comes before /usr/bin/hpc in PATH. Remove it if it is an old copy.")
		}
	}
	if b, err := os.ReadFile(oldDropin); err == nil {
		if !oldDropinRe.Match(b) {
			return nil, fmt.Errorf(`%s was changed after install.sh wrote it, or was written by hand.
hpc setup writes its Docker settings to %s, and both files would apply.
Move your own changes to another file in %s, remove %s, and run hpc setup again`, oldDropin, override, dropinDir, oldDropin)
		}
		files = append(files, oldDropin)
	}
	return files, nil
}

// removeOld removes what oldFiles found. The env file and token stay.
func removeOld(files []string) error {
	if len(files) == 0 {
		return nil
	}
	// disable first, so the old enable link does not point to a removed file
	_ = exec.Command("systemctl", "disable", unit).Run()
	for _, p := range files {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	fmt.Printf("Removed the install.sh files: %s. Settings and pairing are kept.\n", strings.Join(files, ", "))
	return nil
}

// placeState moves the state directory (and the token in it) to where the
// service expects it: /var/lib/private with a link for DynamicUser, else
// /var/lib. systemd makes this move itself when DynamicUser changes, but
// SELinux (EL9) denies it, and the service then fails at STATE_DIRECTORY.
func placeState(dynamic bool) error {
	const public, private = "/var/lib/hyperplane-client", "/var/lib/private/hyperplane-client"
	fi, err := os.Lstat(public)
	if err != nil {
		return nil // nothing yet: systemd creates it
	}
	isLink := fi.Mode()&fs.ModeSymlink != 0
	if isLink == dynamic {
		return nil
	}
	_ = exec.Command("systemctl", "stop", unit).Run()
	if !dynamic {
		if err := os.Remove(public); err != nil {
			return err
		}
		return os.Rename(private, public)
	}
	if err := os.MkdirAll("/var/lib/private", 0o700); err != nil {
		return err
	}
	if err := os.Rename(public, private); err != nil {
		return err
	}
	return os.Symlink("private/hyperplane-client", public)
}

// Write then rename, so a crash never leaves a half-written file.
func writeFile(path, text string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.WriteFile(path+".new", []byte(text), mode); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

var codeRe = regexp.MustCompile(`Enter the code: ([A-Z0-9-]+)`)

// showPairing prints hpc's pairing banner (internal/auth/mothership.go) as
// is, so the wording lives in one place, and waits until pairing is done.
func showPairing(since string) error {
	if _, err := os.Stat(tokenFile); err == nil {
		fmt.Println(unit, "restarted, already paired")
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	journal := func() string {
		out, _ := exec.Command("journalctl", "-u", unit, "--since", since, "-o", "cat").Output()
		return string(out)
	}
	code := ""
	fmt.Println("Waiting for a pairing code (up to 20 seconds)...")
	for i := 0; i < 20 && code == ""; i++ {
		if sleep(ctx, time.Second) {
			return nil
		}
		code = lastCode(journal())
	}
	if code == "" {
		log := journal()
		if errs := errorLines(log); errs != "" {
			fmt.Println("hpc failed to start:\n" + errs)
			if strings.Contains(log, "x509") || strings.Contains(log, "certificate") {
				fmt.Println("\nThe server's certificate is not trusted. If hyperplane uses a private CA, copy the\n" +
					"CA certificate to this machine and run: sudo hpc setup --ssl-cert-file /etc/hyperplane-client/ca.pem")
			}
			return errors.New("hpc did not start")
		}
		fmt.Println("No pairing code yet. Watch for it with: journalctl -u", unit, "-f")
		return nil
	}
	fmt.Println("\n" + lastBanner(journal()))
	fmt.Println("(Ctrl+C stops waiting. hpc keeps waiting for pairing in the background.)")
	for {
		if _, err := os.Stat(tokenFile); err == nil {
			fmt.Println("Paired.", unit, "is running.")
			return nil
		}
		if sleep(ctx, time.Second) {
			fmt.Println("\nStopped waiting. hpc still pairs in the background: journalctl -u", unit, "-f")
			return nil
		}
		// An expired code makes hpc restart with a new one
		log := journal()
		if c := lastCode(log); c != "" && c != code {
			code = c
			fmt.Println("\nThe code expired.\n" + lastBanner(log))
		}
	}
}

// sleep returns true if ctx was canceled first.
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}

func lastCode(log string) string {
	m := codeRe.FindAllStringSubmatch(log, -1)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1][1]
}

// lastBanner returns the last block between two lines of "=" in log.
func lastBanner(log string) string {
	var last, cur []string
	in := false
	for _, l := range strings.Split(log, "\n") {
		rule := l != "" && strings.Trim(l, "=") == ""
		switch {
		case rule && in:
			last, in = append(cur, l), false
		case rule:
			cur, in = []string{l}, true
		case in:
			cur = append(cur, l)
		}
	}
	return strings.Join(last, "\n")
}

func errorLines(log string) string {
	var out []string
	for _, l := range strings.Split(log, "\n") {
		if strings.Contains(l, " ERROR ") || strings.HasPrefix(l, "cannot ") || strings.HasPrefix(l, "server-url ") {
			out = append(out, l)
		}
	}
	if len(out) > 3 {
		out = out[len(out)-3:]
	}
	return strings.Join(out, "\n")
}
