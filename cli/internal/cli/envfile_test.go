package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeEnv(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "app.env")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseEnvFile(t *testing.T) {
	p := writeEnv(t, "# comment\n\nA=1\nexport B=two words\nC=\"quoted # kept\"\nD='single'\nE=\nF = spaced\nG=a=b\n")
	got, err := parseEnvFile(p)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A": "1", "B": "two words", "C": "quoted # kept", "D": "single", "E": "", "F": "spaced", "G": "a=b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseEnvFileErrorsNameLineNotValue(t *testing.T) {
	cases := map[string]string{
		"A=1\nnot a pair\n":       ":2:",
		"A=1\n=novalue\n":         ":2:",
		"TOKEN=\"hunter2secret\n": ":1:",
		"BAD KEY=x\n":             ":1:",
	}
	for body, wantLine := range cases {
		p := writeEnv(t, body)
		_, err := parseEnvFile(p)
		if err == nil {
			t.Fatalf("%q: want error", body)
		}
		msg := err.Error()
		if !strings.Contains(msg, p) || !strings.Contains(msg, wantLine) {
			t.Errorf("%q: error %q lacks file or line", body, msg)
		}
		for _, secret := range []string{"hunter2secret", "novalue"} {
			if strings.Contains(msg, secret) {
				t.Errorf("error leaks a value: %q", msg)
			}
		}
	}
	if _, err := parseEnvFile(filepath.Join(t.TempDir(), "missing.env")); err == nil {
		t.Fatal("missing file: want error")
	}
}

func TestCreateEnvMergeOrder(t *testing.T) {
	f1 := writeEnv(t, "A=file1\nB=file1\nC=file1\n")
	f2 := writeEnv(t, "B=file2\nC=file2\n")
	o := &createOpts{timeout: "300s", envFiles: []string{f1, f2}, envs: []string{"C=flag"}}
	req, err := o.request("base")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A": "file1", "B": "file2", "C": "flag"}
	if !reflect.DeepEqual(req.EnvVars, want) {
		t.Fatalf("got %v, want %v", req.EnvVars, want)
	}
	o = &createOpts{timeout: "300s"}
	if req, err = o.request("base"); err != nil || req.EnvVars != nil {
		t.Fatalf("no env: %v %v", req.EnvVars, err)
	}
	o = &createOpts{timeout: "300s", envs: []string{"X=1"}}
	if req, err = o.request("base"); err != nil || req.EnvVars["X"] != "1" {
		t.Fatalf("flag only: %v %v", req.EnvVars, err)
	}
}
