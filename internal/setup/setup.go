// Package setup is "hpc setup": it writes the settings, and the systemd
// override for Docker access, and (re)starts the service. As root it sets
// up the system service, and moves an install.sh installation over to the
// package. As a user it sets up that user's service (a user install).
package setup

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/subtype-space/hyperplane-client/internal/config"
)

const (
	unit      = "hyperplane-client"
	dropinDir = "/etc/systemd/system/hyperplane-client.service.d"
	override  = dropinDir + "/setup.conf"
	oldDropin = dropinDir + "/rootless-docker.conf"
	oldUnit   = "/etc/systemd/system/hyperplane-client.service"
	dockerKey = "HYPERPLANE_DOCKER"
	socketKey = "HYPERPLANE_DOCKER_SOCKET"
	joinKey   = "HYPERPLANE_JOIN"
	// The packages default socket, and the group that can open it
	rootfulSocket = "/var/run/docker.sock"
)

// Flag name -> env file key
var keys = map[string]string{
	"server-url":         "HYPERPLANE_SERVER_URL",
	"client-id":          "HYPERPLANE_CLIENT_ID",
	"heartbeat-interval": "HYPERPLANE_HEARTBEAT_INTERVAL",
	"docker":             dockerKey,
	"docker-socket":      socketKey,
	"ssl-cert-file":      "SSL_CERT_FILE",
	"insecure":           "HYPERPLANE_INSECURE",
}

// where is the service setup configures: the system service (as root), or
// the user service of the user who runs it (a user install).
type where struct {
	user                 bool
	env, token, unitFile string
}

var system = where{
	env:      "/etc/hyperplane-client/env",
	token:    "/var/lib/hyperplane-client/token",
	unitFile: "/usr/lib/systemd/system/hyperplane-client.service", // installed by the package
}

func here() (where, error) {
	if os.Geteuid() == 0 {
		return system, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return where{}, err
	}
	// The same paths as %h/... in the user unit
	return where{
		user:     true,
		env:      home + "/.config/hyperplane-client/env",
		token:    home + "/.local/state/hyperplane-client/token",
		unitFile: home + "/.config/systemd/user/hyperplane-client.service", // installed by install.sh
	}, nil
}

func (w where) systemctl(args ...string) *exec.Cmd {
	if w.user {
		args = append([]string{"--user"}, args...)
	}
	return exec.Command("systemctl", args...)
}

func (w where) logs() string {
	if w.user {
		return "journalctl --user -u " + unit
	}
	return "journalctl -u " + unit
}

func (w where) journal(args ...string) *exec.Cmd {
	args = append([]string{"-u", unit, "-o", "cat", "--no-pager"}, args...)
	if w.user {
		args = append([]string{"--user"}, args...)
	}
	return exec.Command("journalctl", args...)
}

func Run(args []string) error {
	changes, err := parseArgs(args)
	if err != nil {
		return err
	}
	w, err := here()
	if err != nil {
		return err
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("systemd not found. Without it, run hpc directly: hpc --server-url URL")
	}

	// Everything is checked before any file changes.
	if _, err := os.Stat(w.unitFile); err != nil {
		if w.user {
			return fmt.Errorf("%s is missing. As a user, hpc setup configures the user service that install.sh installs.\n"+
				"Run install.sh without sudo first. For the system service, run: sudo hpc setup", w.unitFile)
		}
		return fmt.Errorf("%s is missing. hpc setup configures the service that the hyperplane-client package installs.\n"+
			"Install the package first, or run hpc in the foreground: hpc --server-url URL", w.unitFile)
	}
	if err := otherService(w); err != nil {
		return err
	}
	lines, err := readLines(w.env)
	if err != nil {
		return err
	}
	if err := keepDocker(w, parseEnv(lines), changes); err != nil {
		return err
	}
	lines = merge(lines, changes)
	if err := checkLines(w.env, lines); err != nil {
		return err
	}
	env := parseEnv(lines)
	if err := validate(env); err != nil {
		return err
	}
	ovr := ""
	if env[dockerKey] == "true" {
		if ovr, err = checkDocker(w, orDefault(env[socketKey], rootfulSocket)); err != nil {
			return err
		}
	}
	var old []string
	if !w.user {
		if old, err = oldFiles(); err != nil {
			return err
		}
	}

	if err := removeOld(old); err != nil {
		return err
	}
	if len(changes) > 0 {
		if err := writeFile(w.env, strings.Join(lines, "\n")+"\n", 0o600); err != nil {
			return err
		}
		fmt.Println("Wrote", w.env)
	}
	if !w.user {
		if err := writeOverride(ovr); err != nil {
			return err
		}
		if err := placeState(); err != nil {
			return err
		}
	}
	// A join string pairs this machine again, so the old token must not win over it.
	if changes[joinKey] != "" && paired(w.token) {
		if err := os.Remove(w.token); err != nil {
			return err
		}
		fmt.Println("Removed the old token. The join string pairs this machine again.")
	}

	started := time.Now().Format("2006-01-02 15:04:05")
	for _, c := range [][]string{{"daemon-reload"}, {"enable", unit}, {"restart", unit}} {
		if out, err := w.systemctl(c...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %v\n%s", strings.Join(c, " "), err, out)
		}
	}
	if w.user {
		lingerNote()
	}
	return showPairing(w, started)
}

// otherService stops setup if the other kind of service is set up too,
// so that two clients never report the same machine.
func otherService(w where) error {
	if w.user {
		if exec.Command("systemctl", "is-enabled", "--quiet", unit).Run() != nil &&
			exec.Command("systemctl", "is-active", "--quiet", unit).Run() != nil {
			return nil
		}
		u, err := user.Current()
		if err != nil {
			return err
		}
		return fmt.Errorf("the system service %s is set up on this machine. With this user install too, two clients would report it.\n%s",
			unit, moveCommands(w, u.Uid, u.Gid))
	}
	links, _ := filepath.Glob("/home/*/.config/systemd/user/*.wants/" + unit + ".service")
	if len(links) > 0 {
		return fmt.Errorf("a user install of %s is enabled (%s). With the system service too, two clients would report this machine.\n"+
			"Remove it first, as that user: systemctl --user disable --now %s", unit, links[0], unit)
	}
	return nil
}

// moveCommands are the steps from the system service to a user install.
// Each indented line can be pasted into a shell as it is.
func moveCommands(w where, uid, gid string) string {
	m := "Move it to this user install first:\n  sudo systemctl disable --now " + unit + "\n"
	if !paired(w.token) {
		// install, not a redirect: if sudo fails, no token file (an empty one would count as paired).
		// The directory belongs to this user, so the user service can use it.
		m += "To keep the pairing, copy its token (skip this if the service was never paired):\n" +
			"  mkdir -p " + shellQuote(filepath.Dir(w.token)) + "\n" +
			"  sudo install -m 600 -o " + uid + " -g " + gid + " " + shellQuote(system.token) + " " + shellQuote(w.token) + "\n"
	}
	return m + "Then run this again."
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// keepDocker keeps Docker access for a system service set up before
// --docker existed, when access came with the docker group. A service that
// runs as a user for rootless Docker must move to a user install.
func keepDocker(w where, env, changes map[string]string) error {
	if w.user {
		// A user install reads the user's own rootless socket by default
		if changes[dockerKey] == "true" && env[socketKey] == "" && changes[socketKey] == "" {
			changes[socketKey] = fmt.Sprintf("/run/user/%d/docker.sock", os.Getuid())
		}
		return nil
	}
	_, given := changes[dockerKey]
	for _, p := range []string{override, oldDropin} {
		b, _ := os.ReadFile(p)
		if m := regexp.MustCompile(`(?m)^User=(\S+)$`).FindSubmatch(b); m != nil && !(given && changes[dockerKey] == "") {
			return fmt.Errorf(`the service runs as %[1]s for rootless Docker. hpc setup no longer does that. A user install runs as %[1]s instead.
To move to a user install (the pairing is kept), run as %[1]s, without sudo:
  curl -fsSLO https://raw.githubusercontent.com/subtype-space/hyperplane-client/main/install.sh
  bash install.sh --docker SERVER_URL
It tells you how to stop this system service first.
To keep the system service without Docker instead: sudo hpc setup --docker=false`, m[1])
		}
	}
	if given || env[dockerKey] != "" {
		return nil
	}
	for _, p := range []string{override, oldUnit} {
		if b, _ := os.ReadFile(p); regexp.MustCompile(`(?m)^SupplementaryGroups=docker$`).Match(b) {
			changes[dockerKey] = "true"
			fmt.Println("Docker access is kept. It is now the setting", dockerKey+"=true in", w.env)
			break
		}
	}
	return nil
}

// checkDocker checks the socket for --docker. It returns the override that
// gives a system service access. Docker that is not running yet is a note,
// not an error: hpc sends host metrics until Docker starts.
func checkDocker(w where, socket string) (string, error) {
	notRunning := func() (string, error) {
		fmt.Printf("Note: Docker is not running yet (nothing at %s). hpc sends host metrics only until it is.\n", socket)
		return "", nil
	}
	if w.user {
		// hpc runs as this user, so this is exactly what hpc can open
		c, err := net.DialTimeout("unix", socket, 2*time.Second)
		switch {
		case err == nil:
			c.Close()
			fmt.Println("Docker:", socket, "can be read")
			return "", nil
		case errors.Is(err, fs.ErrPermission):
			return "", fmt.Errorf("you cannot open %s, and hpc runs with your permissions.\n"+
				"Use a socket you can open (--docker-socket), or join the group that owns it", socket)
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
			return notRunning()
		default:
			return "", fmt.Errorf("docker socket %s: %w", socket, err)
		}
	}

	// The service does not see every path: home directories are hidden from
	// it (ProtectHome), and parent directories can block it. So setup only
	// sets up the standard socket, which it can check.
	if socket != rootfulSocket && socket != "/run/docker.sock" {
		fmt.Printf("Note: hpc setup gives the system service access only to %s. For %s, give it access yourself\n"+
			"in another file in %s. Until then, hpc sends host metrics only.\n", rootfulSocket, socket, dropinDir)
		return "", nil
	}
	out, err := exec.Command("getent", "group", "docker").Output()
	f := strings.Split(strings.TrimSpace(string(out)), ":")
	if err != nil || len(f) < 3 {
		// systemd refuses a group that does not exist, so no override yet
		fmt.Println("Note: there is no docker group, so Docker is not installed. hpc sends host metrics only.\n" +
			"After you install Docker, run sudo hpc setup again.")
		return "", nil
	}
	fi, err := os.Stat(socket)
	if errors.Is(err, fs.ErrNotExist) {
		_, err := notRunning()
		return groupOverride, err
	}
	if err != nil {
		return "", err
	}
	st, _ := fi.Sys().(*syscall.Stat_t)
	if fi.Mode()&fs.ModeSocket == 0 || st == nil || fmt.Sprint(st.Gid) != f[2] || fi.Mode().Perm()&0o060 != 0o060 {
		return "", fmt.Errorf("the docker group cannot open %s (mode %v, group id %v). --docker gives the service the docker group,\n"+
			"which opens Docker's standard socket. Check that Docker is set up as usual", socket, fi.Mode(), st.Gid)
	}
	if c, err := net.DialTimeout("unix", socket, 2*time.Second); err != nil {
		_, _ = notRunning() // a socket file can stay after Docker stops
	} else {
		c.Close()
	}
	fmt.Println("Docker: the service gets the docker group for", socket)
	return groupOverride, nil
}

const groupOverride = "# Written by hpc setup. Run hpc setup again instead of editing this file.\n" +
	"# The docker group is for the container list (--docker). It is root-equivalent.\n" +
	"[Service]\nSupplementaryGroups=docker\n"

// lingerNote: a user service starts at login. Lingering starts it at boot.
func lingerNote() {
	u, err := user.Current()
	if err != nil {
		return
	}
	if _, err := os.Stat("/var/lib/systemd/linger/" + u.Username); err != nil {
		fmt.Printf("Note: this user service starts when %[1]s logs in, and stops after the last logout.\n"+
			"To run it from boot without a login, turn on lingering (needs root once): sudo loginctl enable-linger %[1]s\n", u.Username)
	}
}

func parseArgs(args []string) (map[string]string, error) {
	f := flag.NewFlagSet("hpc setup", flag.ContinueOnError)
	f.Usage = func() {
		fmt.Fprint(f.Output(), `Usage: sudo hpc setup [options] [SERVER_URL]

Configures the hyperplane-client service. It does not install the service.
As root, it configures the system service that the package installed, with
settings in `+system.env+`.
As a user, it configures that user's service that install.sh installed,
with settings in ~/.config/hyperplane-client/env.
It enables and (re)starts the service, and shows the pairing code.
Run it again to change settings. It keeps the settings you do not give and
the existing pairing. An empty value (--client-id "") removes a setting.

SERVER_URL is your hyperplane URL. Without a protocol, https:// is used.
It can also be a join string (hpj1...) from the Monitors page in hyperplane:
that sets the URL and the client id, and pairs without a code.

Options:
`)
		f.PrintDefaults()
	}
	f.String("server-url", "", "same as SERVER_URL")
	f.String("client-id", "", "name of this machine (default: hostname)")
	f.String("heartbeat-interval", "", "how often hpc checks in, e.g. 30s")
	f.Bool("docker", false, "also send the container list, and give the service Docker access (--docker=false turns it off)")
	f.String("docker-socket", "", "Docker socket, with --docker (default: "+rootfulSocket+", or your rootless socket for a user install)")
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
	if changes[dockerKey] == "false" {
		changes[dockerKey] = "" // off is the default, so the line goes
	}
	if strings.HasPrefix(url, "hpj1.") {
		join, err := decodeJoin(url)
		if err != nil {
			return nil, err
		}
		for k, v := range join {
			changes[k] = v
		}
	} else if url != "" {
		changes["HYPERPLANE_SERVER_URL"] = url
		changes[joinKey] = "" // a used or stale join code must not stop pairing with a code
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
func checkLines(path string, lines []string) error {
	for i, l := range lines {
		if strings.HasSuffix(l, `\`) {
			return fmt.Errorf("%s line %d ends with a backslash, which joins it with the next line. Remove it", path, i+1)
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
	for _, k := range []string{"HYPERPLANE_INSECURE", dockerKey} {
		if v := env[k]; v != "" && v != "true" && v != "false" {
			return fmt.Errorf("%s must be true or false: %q", k, v)
		}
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
	for _, name := range []string{"server-url", "client-id", "heartbeat-interval", "docker", "docker-socket", "ssl-cert-file", "insecure"} {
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

// placeState moves the state directory (and the token in it) to where
// DynamicUser expects it, /var/lib/private with a link. A service that ran
// as a user for rootless Docker (before user installs) has it in /var/lib.
// systemd makes this move itself, but SELinux (EL9) denies it, and the
// service then fails at STATE_DIRECTORY.
func placeState() error {
	const public, private = "/var/lib/hyperplane-client", "/var/lib/private/hyperplane-client"
	fi, err := os.Lstat(public)
	if err != nil || fi.Mode()&fs.ModeSymlink != 0 {
		return nil // nothing yet (systemd creates it), or already in place
	}
	_ = exec.Command("systemctl", "stop", unit).Run()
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

var clientCodeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// decodeJoin reads a join string from the Monitors page: "hpj1." and base64url JSON.
// The URL and client id are checked by validate, like any other setting.
func decodeJoin(s string) (map[string]string, error) {
	var j struct {
		URL        string `json:"url"`
		ClientID   string `json:"client_id"`
		ClientCode string `json:"client_code"`
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(s, "hpj1."))
	if err == nil {
		err = json.Unmarshal(b, &j)
	}
	if err != nil || j.URL == "" || j.ClientID == "" || !clientCodeRe.MatchString(j.ClientCode) {
		return nil, errors.New("the join string is damaged. Copy it again from the Monitors page in hyperplane")
	}
	return map[string]string{"HYPERPLANE_SERVER_URL": j.URL, "HYPERPLANE_CLIENT_ID": j.ClientID, joinKey: j.ClientCode}, nil
}

var codeRe = regexp.MustCompile(`Enter the code: ([A-Z0-9-]+)`)

// showPairing prints hpc's pairing banner (internal/auth/mothership.go) as
// is, so the wording lives in one place, and waits until pairing is done.
func showPairing(w where, since string) error {
	if paired(w.token) {
		fmt.Println(unit, "restarted, paired")
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	journal := func() string {
		out, _ := w.journal("--since", since).Output()
		return string(out)
	}
	code := ""
	fmt.Println("Waiting for a pairing code (up to 20 seconds)...")
	for i := 0; i < 20 && code == ""; i++ {
		if sleep(ctx, time.Second) {
			return nil
		}
		// A join string pairs without a code.
		if paired(w.token) {
			fmt.Println("Paired.", unit, "is running.")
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
		fmt.Println("No pairing code yet. Watch for it with:", w.logs(), "-f")
		return nil
	}
	fmt.Println("\n" + lastBanner(journal()))
	fmt.Println("(Ctrl+C stops waiting. hpc keeps waiting for pairing in the background.)")
	for {
		if paired(w.token) {
			fmt.Println("Paired.", unit, "is running.")
			return nil
		}
		if sleep(ctx, time.Second) {
			fmt.Println("\nStopped waiting. hpc still pairs in the background:", w.logs(), "-f")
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

// paired: hpc treats an empty token file as no pairing
func paired(token string) bool {
	fi, err := os.Stat(token)
	return err == nil && fi.Size() > 0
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
