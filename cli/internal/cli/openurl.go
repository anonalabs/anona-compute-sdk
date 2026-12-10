package cli

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// githubOrigin is where `runners connect` sends you to install the GitHub App.
const githubOrigin = "https://github.com"

// checkOpenURL decides whether raw, a URL a server handed us, is safe to pass
// to the OS URL opener. On Windows that is rundll32 url.dll,FileProtocolHandler,
// which also launches local and UNC paths and any registered scheme, so a
// hostile or spoofed server must not get to choose what it opens.
//
// raw must be an absolute https URL on the same host and port as trusted (the
// configured origin). Plain http is allowed only for a loopback host, for a
// dashboard run locally. Userinfo, backslashes, quotes and whitespace are
// refused outright: they are how a URL is made to read as one host and open
// another. Host comparison is exact apart from case, so a trailing dot or a
// suffix (dashboard.example.com.evil.com) does not match.
func checkOpenURL(raw, trusted string) error {
	if raw == "" {
		return errors.New("empty URL")
	}
	if strings.ContainsAny(raw, "\\\"'<>`^{|}") {
		return errors.New("URL contains characters a browser URL never needs")
	}
	for _, r := range raw {
		if r <= ' ' || r == 0x7f {
			return errors.New("URL contains whitespace or control characters")
		}
	}
	t, err := url.Parse(trusted)
	if err != nil || t.Host == "" || (t.Scheme != "https" && t.Scheme != "http") {
		return fmt.Errorf("no valid trusted origin to compare against (%q)", trusted)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("unparseable URL: %v", err)
	}
	if u.Opaque != "" || u.Host == "" {
		return errors.New("not an absolute URL with a host")
	}
	if u.User != nil {
		return errors.New("URL carries a user name")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return errors.New("plain http is allowed only for a local (loopback) host")
		}
	default:
		return fmt.Errorf("scheme %q is not https", u.Scheme)
	}
	if !strings.EqualFold(u.Hostname(), t.Hostname()) || effectivePort(u) != effectivePort(t) {
		return fmt.Errorf("host %q is not %q", u.Host, t.Host)
	}
	return nil
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "http" {
		return "80"
	}
	return "443"
}

// openTrustedURL opens raw in the browser only if checkOpenURL accepts it
// against trusted, logging why not otherwise. The caller has already printed
// raw, so the user can still open it by hand. It reports whether it opened.
func (a *app) openTrustedURL(raw, trusted string) bool {
	if err := checkOpenURL(raw, trusted); err != nil {
		a.logf("Warning: not opening the URL in a browser (%v). Check it before you open it yourself.\n", err)
		return false
	}
	if err := openBrowser(raw); err != nil {
		a.logf("Could not open a browser (%v); open the URL yourself.\n", err)
		return false
	}
	return true
}

// openBrowser starts the platform's URL opener; it does not wait for it. Call
// it only through openTrustedURL.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return errors.New("no display")
		}
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
