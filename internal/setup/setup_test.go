package setup

import (
	"os"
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
	if err != nil || c["HYPERPLANE_SERVER_URL"] != "https://hp.example.com" || c["HYPERPLANE_CLIENT_ID"] != "web-1" || len(c) != 2 {
		t.Fatalf("%v %v", c, err)
	}
	if _, err := parseArgs([]string{"a", "b"}); err == nil {
		t.Fatal("two URLs accepted")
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
	if err := checkLines([]string{"# note \\", "HYPERPLANE_INSECURE=true"}); err == nil {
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
