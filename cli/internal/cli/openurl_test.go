package cli

import "testing"

func TestCheckOpenURL(t *testing.T) {
	const dash = "https://dashboard.example.com"
	ok := []struct{ raw, trusted string }{
		{"https://dashboard.example.com/device?user_code=ABCD-EFGH", dash},
		{"https://dashboard.example.com:443/device", dash},
		{"https://DASHBOARD.example.com/device", dash},
		{"HTTPS://dashboard.example.com/device", dash},
		{"https://dashboard.example.com/device", dash + "/"},
		{"https://github.com/apps/anona/installations/new?state=x.y", githubOrigin},
		// A local dashboard during development.
		{"http://localhost:3000/device?user_code=A", "http://localhost:3000"},
		{"http://127.0.0.1:3000/device", "http://127.0.0.1:3000"},
		{"https://localhost:3000/device", "http://localhost:3000"},
	}
	for _, c := range ok {
		if err := checkOpenURL(c.raw, c.trusted); err != nil {
			t.Errorf("checkOpenURL(%q, %q) = %v, want nil", c.raw, c.trusted, err)
		}
	}

	bad := []struct{ raw, trusted string }{
		{"https://evil.example.com/device", dash},
		{"https://dashboard.example.com.evil.com/device", dash},
		{"https://dashboard.example.com./device", dash},
		{"https://dashboard.example.com@evil.com/device", dash},
		{"https://user:pw@dashboard.example.com/device", dash},
		{"https://dashboard.example.com:8443/device", dash},
		{"http://dashboard.example.com/device", dash},
		{"file:///C:/Windows/System32/calc.exe", dash},
		{"file://dashboard.example.com/share/x.exe", dash},
		{`\\evil.example.com\share\payload.exe`, dash},
		{`https://dashboard.example.com\@evil.com/x`, dash},
		{"javascript:alert(1)", dash},
		{"JavaScript:alert(1)", dash},
		{"ms-msdt:/id PCWDiagnostic", dash},
		{"https:dashboard.example.com/device", dash},
		{"//dashboard.example.com/device", dash},
		{"/device", dash},
		{"", dash},
		{"C:\\Windows\\System32\\calc.exe", dash},
		{"https://dashboard.example.com/a b", dash},
		{"https://dashboard.example.com/a\"b", dash},
		{"https://dashboard.example.com/device", ""},
		{"https://dashboard.example.com/device", "not a url"},
		{"https://evil.com/apps/x", githubOrigin},
		// http stays loopback-only, even if the configured dashboard is plain http.
		{"http://dashboard.example.com/device", "http://dashboard.example.com"},
		{"http://localhost:3001/device", "http://localhost:3000"},
		{"http://localhost.evil.com:3000/device", "http://localhost:3000"},
	}
	for _, c := range bad {
		if err := checkOpenURL(c.raw, c.trusted); err == nil {
			t.Errorf("checkOpenURL(%q, %q) = nil, want a refusal", c.raw, c.trusted)
		}
	}
}
