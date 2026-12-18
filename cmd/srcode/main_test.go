package main

import (
	"testing"
)

func TestEmbedSpecsAllEnabled(t *testing.T) {
	specs, mounts := embedSpecs("dsh", 7781, "/home/user/project", "kimi", 7783)
	if len(specs) != 2 || len(mounts) != 2 {
		t.Fatalf("got %d specs, %d mounts; want 2 each", len(specs), len(mounts))
	}

	dsh := specs[0]
	if dsh.Name != "dsh" || dsh.Title != "DeepSeek Harness" || dsh.Cmd != "dsh" {
		t.Errorf("dsh spec identity wrong: %+v", dsh)
	}
	if dsh.Dir != "/home/user/project" {
		t.Errorf("dsh Dir = %q, want /home/user/project", dsh.Dir)
	}
	if dsh.HealthPath != "/" {
		t.Errorf("dsh HealthPath = %q, want /", dsh.HealthPath)
	}
	if dsh.URLPattern == "" {
		t.Error("dsh URLPattern empty; want a capture pattern for the start URL")
	}
	if !hasArg(dsh.Args, "{port}") {
		t.Errorf("dsh Args %v missing the {port} placeholder (--port is passed explicitly)", dsh.Args)
	}
	if !hasArg(dsh.Args, "127.0.0.1") {
		t.Errorf("dsh Args %v must pin --host 127.0.0.1", dsh.Args)
	}

	kimi := specs[1]
	if kimi.Name != "kimi" || kimi.Title != "Kimi Code" || kimi.Cmd != "kimi" {
		t.Errorf("kimi spec identity wrong: %+v", kimi)
	}
	if !hasArg(kimi.Args, "{port}") {
		t.Errorf("kimi Args %v missing the {port} placeholder", kimi.Args)
	}
	if !hasArg(kimi.Args, "--json") || !kimi.JSONReady {
		t.Errorf("kimi spec %+v must use --json ready-line capture", kimi)
	}

	for i, want := range []int{7781, 7783} {
		if mounts[i].ListenPort != want {
			t.Errorf("mounts[%d].ListenPort = %d, want %d", i, mounts[i].ListenPort, want)
		}
	}
}

func TestEmbedSpecsDisabled(t *testing.T) {
	for _, tc := range []struct {
		name, dsh, kimi         string
		dshPort, kimiPort, want int
	}{
		{"empty dsh cmd", "", "kimi", 7781, 7783, 1},
		{"zero dsh port", "dsh", "kimi", 0, 7783, 1},
		{"empty kimi cmd", "dsh", "", 7781, 7783, 1},
		{"zero kimi port", "dsh", "kimi", 7781, 0, 1},
		{"all disabled", "", "", 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			specs, mounts := embedSpecs(tc.dsh, tc.dshPort, "", tc.kimi, tc.kimiPort)
			if len(specs) != tc.want || len(mounts) != tc.want {
				t.Fatalf("got %d specs, %d mounts, want %d each", len(specs), len(mounts), tc.want)
			}
		})
	}
}

func hasArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}
