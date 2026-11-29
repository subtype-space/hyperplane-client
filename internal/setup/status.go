package setup

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// Status prints what systemd and the journal know about the service. It
// changes nothing. Without root some details are unreadable, and it says so.
func Status(version string) error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return fmt.Errorf("systemd not found, so there is no service. hpc %s", version)
	}
	out, _ := exec.Command("systemctl", "show", unit, "-p", "LoadState", "-p", "ActiveState", "-p", "SubState",
		"-p", "UnitFileState", "-p", "NRestarts", "-p", "ActiveEnterTimestamp").Output()
	p := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			p[k] = v
		}
	}
	if p["LoadState"] == "not-found" {
		fmt.Printf("service:   not installed. Install the package, then run: sudo hpc setup URL\nbinary:    %s\n", version)
		return nil
	}
	root := os.Geteuid() == 0
	unknown := "unknown (run with sudo)"

	since := ""
	if p["ActiveState"] == "active" {
		since = " since " + p["ActiveEnterTimestamp"]
	}
	fmt.Printf("service:   %s (%s)%s, %s, %s restarts\n", p["ActiveState"], p["SubState"], since, p["UnitFileState"], p["NRestarts"])

	log, _ := exec.Command("journalctl", "-u", unit, "-n", "2000", "-o", "cat", "--no-pager").Output()
	running := lastMatch(string(log), `hpc starting .*version=(\S+)`)
	if running != "" && running != version {
		fmt.Printf("binary:    %s, but the service runs %s. Restart it: sudo systemctl restart %s\n", version, running, unit)
	} else {
		fmt.Printf("binary:    %s\n", version)
	}

	if lines, err := readLines(envFile); err != nil {
		fmt.Println("settings: ", unknown)
	} else {
		env := parseEnv(lines)
		fmt.Printf("server:    %s\n", orDefault(env["HYPERPLANE_SERVER_URL"], "not set: run sudo hpc setup URL"))
		fmt.Printf("client id: %s\n", orDefault(env["HYPERPLANE_CLIENT_ID"], "hostname"))
	}

	docker := "none (no docker group, no container list)"
	if b, err := os.ReadFile(override); err == nil {
		if u := lastMatch(string(b), `(?m)^User=(\S+)`); u != "" {
			docker = "rootless, runs as " + u
		} else if strings.Contains(string(b), "SupplementaryGroups=docker") {
			docker = "docker group"
		}
	}
	fmt.Printf("docker:    %s\n", docker)

	switch _, err := os.Stat(tokenFile); {
	case err == nil:
		fmt.Println("paired:    yes")
	case !root:
		fmt.Println("paired:   ", unknown)
	default:
		if code := lastMatch(string(log), `Enter the code: ([A-Z0-9-]+)`); code != "" {
			fmt.Println("paired:    no, enter the code", code, "on the Monitors page")
		} else {
			fmt.Println("paired:    no")
		}
	}

	// hpc logs only changes, so the last one is the current state
	last := lastMatch(string(log), `(?m)^(.*(?:heartbeats reaching hyperplane|heartbeat failed|ERROR).*)$`)
	if last == "" && !root && len(log) == 0 {
		last = unknown
	}
	// Not running: the reason is in its last lines (config errors are not ERROR lines)
	if p["ActiveState"] == "active" || len(log) == 0 {
		fmt.Printf("last:      %s\n", orDefault(last, "no heartbeat yet"))
	} else {
		lines := strings.Split(strings.TrimSpace(string(log)), "\n")
		fmt.Println("recent:")
		for _, l := range lines[max(0, len(lines)-4):] {
			fmt.Println("  " + l)
		}
	}
	fmt.Printf("logs:      journalctl -u %s\n", unit)
	return nil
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
