package cli

import (
	"strings"
	"testing"
)

func TestSSHConfigQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/home/u/.key":         "/home/u/.key",
		"/Users/Jo Bloggs/k":   `"/Users/Jo Bloggs/k"`,
		`/a"b/c`:               `"/a\"b/c"`,
		`C:\Users\Jo Bloggs\k`: `"C:\\Users\\Jo Bloggs\\k"`,
	} {
		if got := sshConfigQuote(in); got != want {
			t.Errorf("sshConfigQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

// ssh parses -o Key=value with the ssh_config tokenizer, so a path with a
// space must be quoted in the argv too.
func TestSSHOptionsQuotePathsWithSpaces(t *testing.T) {
	f := &sshFiles{key: "/h o/key", cert: "/h o/key-cert.pub", knownHosts: "/h o/known"}
	opts := f.options("pc")
	for _, w := range []string{`IdentityFile="/h o/key"`, `CertificateFile="/h o/key-cert.pub"`, `UserKnownHostsFile="/h o/known"`} {
		found := false
		for _, a := range opts {
			found = found || a == w
		}
		if !found {
			t.Errorf("options missing %s: %q", w, opts)
		}
	}
}

// ssh must not print "Permanently added ..." on first use of a sandbox, and
// host key checking stays accept-new with the CLI's own known_hosts file.
func TestSSHOptionsQuietAndAcceptNew(t *testing.T) {
	f := &sshFiles{key: "/k/key", cert: "/k/key-cert.pub", knownHosts: "/k/known_hosts"}
	joined := strings.Join(f.options("pc"), " ")
	for _, w := range []string{"LogLevel=ERROR", "StrictHostKeyChecking=accept-new", "UserKnownHostsFile=/k/known_hosts"} {
		if !strings.Contains(joined, w) {
			t.Errorf("options missing %s: %q", w, joined)
		}
	}
	if strings.Contains(joined, "StrictHostKeyChecking=no") {
		t.Errorf("host key checking weakened: %q", joined)
	}
}
