package setup

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// Status prints what systemd and the journal know about the service: the
// user service if this user has one, else the system service. It changes
// nothing. Without root some details of the system service are unreadable,
// and it says so.
func Status(version string) error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return fmt.Errorf("systemd not found, so there is no service. hpc %s", version)
	}
	w, err := here()
	if err != nil {
		return err
	}
	if _, err := os.Stat(w.unitFile); w.user && err != nil {
		w = system
	}
	out, _ := w.systemctl("show", unit, "-p", "LoadState", "-p", "ActiveState", "-p", "SubState",
		"-p", "UnitFileState", "-p", "NRestarts", "-p", "ActiveEnterTimestamp").Output()
	p := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			p[k] = v
		}
	}
	if p["LoadState"] == "not-found" {
		fmt.Printf("service:   not installed. Install the package, then run: sudo hpc setup URL\n"+
			"           (or run install.sh without sudo for a user install)\nbinary:    %s\n", version)
		return nil
	}
	readable := w.user || os.Geteuid() == 0
	unknown := "unknown (run with sudo)"

	kind := "system service"
	if w.user {
		kind = "user service"
	}
	since := ""
	if p["ActiveState"] == "active" {
		since = " since " + p["ActiveEnterTimestamp"]
	}
	fmt.Printf("service:   %s, %s (%s)%s, %s, %s restarts\n", kind, p["ActiveState"], p["SubState"], since, p["UnitFileState"], p["NRestarts"])

	logb, _ := w.journal("-n", "2000").Output()
	log := string(logb)
	running := lastMatch(log, `hpc starting .*version=(\S+)`)
	if p["ActiveState"] == "active" {
		log = currentRun(log)
	}
	if running != "" && running != version {
		restart := "sudo systemctl restart " + unit
		if w.user {
			restart = "systemctl --user restart " + unit
		}
		fmt.Printf("binary:    %s, but the service runs %s. Restart it: %s\n", version, running, restart)
	} else {
		fmt.Printf("binary:    %s\n", version)
	}

	lines, err := readLines(w.env)
	env := parseEnv(lines)
	if err != nil {
		fmt.Println("settings: ", unknown)
	} else {
		fmt.Printf("server:    %s\n", orDefault(env["HYPERPLANE_SERVER_URL"], "not set: run hpc setup URL"))
		fmt.Printf("client id: %s\n", orDefault(env["HYPERPLANE_CLIENT_ID"], "hostname"))
	}

	docker := lastMatch(log, `(?m)^.*?((?:docker not running|cannot list docker containers|docker containers readable again).*)$`)
	switch {
	case err != nil:
		fmt.Println("docker:   ", unknown)
	case env[dockerKey] != "true":
		fmt.Println("docker:    off. To send the container list: hpc setup --docker")
	default:
		access := ", with your permissions"
		if !w.user {
			access = ", no docker group: run sudo hpc setup again after you install Docker"
			if b, _ := os.ReadFile(override); strings.Contains(string(b), "SupplementaryGroups=docker") {
				access = ", with the docker group"
			}
		}
		fmt.Printf("docker:    on, %s%s\n", orDefault(env[socketKey], rootfulSocket), access)
		if docker != "" && !strings.HasPrefix(docker, "docker containers readable again") {
			fmt.Println("           " + docker)
		}
	}

	switch {
	case paired(w.token):
		fmt.Println("paired:    yes")
	case !readable:
		fmt.Println("paired:   ", unknown)
	default:
		if code := lastMatch(log, `Enter the code: ([A-Z0-9-]+)`); code != "" {
			fmt.Println("paired:    no, enter the code", code, "on the Monitors page")
		} else {
			fmt.Println("paired:    no")
		}
	}

	last := lastMatch(log, `(?m)^(.*(?:heartbeats reaching hyperplane|heartbeat failed|ERROR).*)$`)
	if last == "" && !readable && len(log) == 0 {
		last = unknown
	}
	// Not running: the reason is in its last lines (config errors are not ERROR lines)
	if p["ActiveState"] == "active" || len(log) == 0 {
		fmt.Printf("last:      %s\n", orDefault(last, "no heartbeat yet"))
	} else {
		lines := strings.Split(strings.TrimSpace(log), "\n")
		fmt.Println("recent:")
		for _, l := range lines[max(0, len(lines)-4):] {
			fmt.Println("  " + l)
		}
	}
	fmt.Printf("logs:      %s\n", w.logs())
	return nil
}

// currentRun returns the log from the last start of hpc. hpc logs only
// changes, and each start begins with no state, so an older run's error
// may never get a "works again" line. main logs the start line under
// systemd before pairing, so a run that waits for pairing is included.
func currentRun(log string) string {
	i := strings.LastIndex(log, "running under systemd supervision")
	if i < 0 {
		return log
	}
	return log[strings.LastIndex(log[:i], "\n")+1:]
}

func lastMatch(s, re string) string {
	m := regexp.MustCompile(re).FindAllStringSubmatch(s, -1)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1][1]
}

func orDefault(v, d string) string {
	if v == "" {
		return d
	}
	return v
}
