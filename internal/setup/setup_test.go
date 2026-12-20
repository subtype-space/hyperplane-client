package setup

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestMergeKeepsOtherLines(t *testing.T) {
	in := []string{"# note", "HYPERPLANE_SERVER_URL=https://old", "CUSTOM=1", "HYPERPLANE_CLIENT_ID=web-1"}
	got := strings.Join(merge(in, map[string]string{
		"HYPERPLANE_SERVER_URL":    "https://new",
		"HYPERPLANE_CLIENT_ID":     "", // removed
		"HYPERPLANE_DOCKER_SOCKET": "/x.sock",
	}), "\n")
	want := "# note\nHYPERPLANE_SERVER_URL=https://new\nCUSTOM=1\nHYPERPLANE_DOCKER_SOCKET=/x.sock"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestParseArgsURLAnywhere(t *testing.T) {
	c, err := parseArgs([]string{"hp.example.com", "--client-id", "web-1"})
	if err != nil || c["HYPERPLANE_SERVER_URL"] != "https://hp.example.com" || c["HYPERPLANE_CLIENT_ID"] != "web-1" || len(c) != 3 {
		t.Fatalf("%v %v", c, err)
	}
	if _, err := parseArgs([]string{"a", "b"}); err == nil {
		t.Fatal("two URLs accepted")
	}
}

func TestParseArgsDocker(t *testing.T) {
	c, _ := parseArgs([]string{"--docker", "https://hp"})
	if v, ok := c[dockerKey]; !ok || v != "true" {
		t.Fatalf("--docker: %v", c)
	}
	c, _ = parseArgs([]string{"--docker=false"})
	if v, ok := c[dockerKey]; !ok || v != "" {
		t.Fatalf("--docker=false must remove the line: %v", c)
	}
	if c, _ = parseArgs([]string{"https://hp"}); func() bool { _, ok := c[dockerKey]; return ok }() {
		t.Fatal("no --docker must keep the current setting")
	}
}

// A user install reads the user's own rootless socket, unless one is given.
func TestKeepDockerUser(t *testing.T) {
	u := where{user: true}
	c := map[string]string{dockerKey: "true"}
	keepDocker(u, map[string]string{}, c)
	if c[socketKey] != fmt.Sprintf("/run/user/%d/docker.sock", os.Getuid()) {
		t.Fatal(c)
	}
	c = map[string]string{dockerKey: "true"}
	keepDocker(u, map[string]string{socketKey: "/var/run/docker.sock"}, c)
	if _, ok := c[socketKey]; ok {
		t.Fatal("a configured socket was replaced")
	}
}

// For a user install, setup opens the socket as hpc will.
func TestCheckDockerUser(t *testing.T) {
	dir := t.TempDir()
	if _, err := checkDocker(where{user: true}, dir+"/missing.sock"); err != nil {
		t.Fatal("Docker not running yet must not stop setup:", err)
	}
	l, err := net.Listen("unix", dir+"/d.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := checkDocker(where{user: true}, dir+"/d.sock"); err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir+"/d.sock", 0)
	if _, err := checkDocker(where{user: true}, dir+"/d.sock"); os.Geteuid() != 0 && err == nil {
		t.Fatal("permission denied accepted")
	}
}

func TestValidate(t *testing.T) {
	for env, ok := range map[string]bool{
		"HYPERPLANE_SERVER_URL=https://hp": true,
		"HYPERPLANE_SERVER_URL=http://hp":  false,
		"":                                 false,
		"HYPERPLANE_SERVER_URL=http://localhost:3000":                       true,
		"HYPERPLANE_SERVER_URL=https://hp\nHYPERPLANE_HEARTBEAT_INTERVAL=5": false,
		"HYPERPLANE_SERVER_URL=https://hp\nSSL_CERT_FILE=/nonexistent":      false,
		"HYPERPLANE_SERVER_URL=https://hp\nHYPERPLANE_DOCKER_SOCKET=x.sock": false,
		"HYPERPLANE_SERVER_URL=https://hp\nHYPERPLANE_DOCKER=yes":           false,
	} {
		if err := validate(parseEnv(strings.Split(env, "\n"))); (err == nil) != ok {
			t.Errorf("%q: %v", env, err)
		}
	}
}

// Migration deletes only a unit exactly as install.sh wrote it.
func TestOldInstallerBinary(t *testing.T) {
	b, err := os.ReadFile("testdata/install-sh.service") // 90c3e1b, as install.sh wrote it
	if err != nil {
		t.Fatal(err)
	}
	old := string(b)
	for _, u := range []string{old, strings.Replace(old, "SupplementaryGroups=docker", "SupplementaryGroups=", 1)} {
		if got := oldInstallerBinary(u); got != "/usr/local/bin/hpc" {
			t.Fatalf("install.sh unit not recognized: %q", got)
		}
	}
	for name, u := range map[string]string{
		"extra setting":  strings.Replace(old, "[Service]\n", "[Service]\nEnvironment=HTTPS_PROXY=http://proxy:3128\n", 1),
		"changed limits": strings.Replace(old, "RestartSec=5s", "RestartSec=30s", 1),
		"own unit":       "[Unit]\nDescription=hyperplane-client (hpc)\n[Service]\nExecStart=/usr/local/bin/hpc\n",
	} {
		if got := oldInstallerBinary(u); got != "" {
			t.Errorf("%s: administrator-modified unit would be deleted", name)
		}
	}
}

func TestOldDropin(t *testing.T) {
	v1 := "# Written by install.sh for the rootless Docker socket /run/user/1000/docker.sock\n[Service]\nDynamicUser=no\nUser=alice\nSupplementaryGroups=\nProtectHome=tmpfs\nBindPaths=-/run/user/1000\n"
	v2 := "# Written by install.sh for the rootless Docker socket /run/user/1000/docker.sock\n# user@ (started at boot by lingering) creates /run/user/1000 first.\n[Unit]\nWants=user@1000.service\nAfter=user@1000.service\n[Service]\nDynamicUser=no\nUser=alice\nSupplementaryGroups=\nProtectHome=tmpfs\nBindPaths=/run/user/1000\n"
	for _, d := range []string{v1, v2} {
		if !oldDropinRe.MatchString(d) {
			t.Errorf("install.sh drop-in not recognized:\n%s", d)
		}
	}
	if oldDropinRe.MatchString(v2 + "ReadWritePaths=/srv\n") {
		t.Error("modified drop-in would be deleted")
	}
}

// A newline in a value must not add a setting, such as HYPERPLANE_INSECURE=true.
func TestValueInjection(t *testing.T) {
	for _, v := range []string{"web-1\nHYPERPLANE_INSECURE=true", "web-1\rX=1", "web\x00", `"web-1"`, `web\`, " web-1"} {
		c, err := parseArgs([]string{"--client-id", v, "https://hp"})
		if err != nil {
			t.Fatal(err)
		}
		lines := merge(nil, c)
		if err := validate(parseEnv(lines)); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
	if err := checkLines("env", []string{"# note \\", "HYPERPLANE_INSECURE=true"}); err == nil {
		t.Error("line continuation accepted")
	}
}

func TestLastBanner(t *testing.T) {
	log := "x\n===\nEnter the code: AAAA-BBBB\n===\nlater\n===\nEnter the code: CCCC-DDDD\n===\n"
	if got := lastBanner(log); got != "===\nEnter the code: CCCC-DDDD\n===" {
		t.Fatal(got)
	}
	if lastCode(log) != "CCCC-DDDD" {
		t.Fatal(lastCode(log))
	}
}

// The move steps must paste into a shell as they are.
func TestMoveCommandsParse(t *testing.T) {
	w := where{user: true, token: t.TempDir() + "/it's here/token"}
	var cmds []string
	for _, l := range strings.Split(moveCommands(w, "1000", "1000"), "\n") {
		if strings.HasPrefix(l, "  ") {
			cmds = append(cmds, l)
		}
	}
	if len(cmds) != 3 {
		t.Fatalf("want 3 commands: %q", cmds)
	}
	if out, err := exec.Command("bash", "-n", "-c", strings.Join(cmds, "\n")).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !strings.Contains(cmds[1], `'\''`) {
		t.Fatal("path not quoted:", cmds[1])
	}
}

// A system service gets access only for the standard socket.
func TestCheckDockerSystemCustomSocket(t *testing.T) {
	if ovr, err := checkDocker(system, "/home/alice/docker.sock"); ovr != "" || err != nil {
		t.Fatalf("%q %v", ovr, err)
	}
}

// A permission error from an earlier run is not the current state, also
// while the new run still waits for pairing ("hpc starting" comes after it).
func TestCurrentRun(t *testing.T) {
	start := "t INFO running under systemd supervision invocation_id=%s\n"
	earlier := fmt.Sprintf(start, "a") + "t INFO hpc starting version=v1\nt WARN cannot list docker containers: x\nt ERROR heartbeat failed error=y\n"
	for name, run := range map[string]string{
		"running": fmt.Sprintf(start, "b") + "Existing pairing configuration found\nt INFO hpc starting version=v2\nt INFO heartbeats reaching hyperplane\n",
		"pairing": fmt.Sprintf(start, "b") + "========\nEnter the code: AAAA-BBBB\n========\n",
	} {
		got := currentRun(earlier + run)
		if got != run {
			t.Errorf("%s: got %q", name, got)
		}
		if lastMatch(got, `(?m)^(.*(?:heartbeats reaching hyperplane|heartbeat failed|ERROR).*)$`) == "t ERROR heartbeat failed error=y" {
			t.Errorf("%s: the earlier run's heartbeat error is shown", name)
		}
	}
	if currentRun("no start line\n") != "no start line\n" {
		t.Error("a log without a start line must stay whole")
	}
}

func TestParseArgsJoin(t *testing.T) {
	code := strings.Repeat("a", 43)
	raw, _ := json.Marshal(map[string]string{"url": "https://hp.lan", "client_id": "nas01", "client_code": code})
	join := "hpj1." + base64.RawURLEncoding.EncodeToString(raw)

	// The join string's name wins over --client-id: hyperplane chose it.
	c, err := parseArgs([]string{"--client-id", "other", join})
	if err != nil || c["HYPERPLANE_SERVER_URL"] != "https://hp.lan" || c["HYPERPLANE_CLIENT_ID"] != "nas01" || c[joinKey] != code {
		t.Fatalf("%v %v", c, err)
	}
	if _, err := parseArgs([]string{join[:len(join)-4]}); err == nil {
		t.Fatal("damaged join string accepted")
	}
	// A plain URL clears an old join code.
	if c, _ := parseArgs([]string{"https://hp.lan"}); func() bool { v, ok := c[joinKey]; return !ok || v != "" }() {
		t.Fatalf("join code kept: %v", c)
	}
}
