package cli

import (
	"bufio"
	"os"
	"strings"
)

// parseEnvFile reads a dotenv-style file: one KEY=VALUE per line, blank lines
// and # comments skipped, an optional leading "export ", and values that may be
// wrapped in single or double quotes. Values are often secrets, so an error
// names the file, the line and sometimes the key, never a value.
func parseEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, usageErr("--env-file: %v", err)
	}
	defer f.Close()
	m := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if n == 1 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "export "); ok {
			line = strings.TrimSpace(rest)
		}
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, usageErr("--env-file %s:%d: expected KEY=VALUE", path, n)
		}
		if strings.ContainsAny(k, " \t") {
			return nil, usageErr("--env-file %s:%d: key %q must not contain whitespace", path, n, k)
		}
		v = strings.TrimSpace(v)
		if len(v) > 0 && (v[0] == '"' || v[0] == '\'') {
			if len(v) < 2 || v[len(v)-1] != v[0] {
				return nil, usageErr("--env-file %s:%d: unterminated quote in the value of %s", path, n, k)
			}
			v = v[1 : len(v)-1]
		}
		m[k] = v
	}
	if err := sc.Err(); err != nil {
		return nil, usageErr("--env-file %s: %v", path, err)
	}
	return m, nil
}

// mergeEnv builds a sandbox's environment: each --env-file in order (later
// files win), then explicit --env flags, which win over every file.
func mergeEnv(files, flags []string) (map[string]string, error) {
	var out map[string]string
	for _, p := range files {
		m, err := parseEnvFile(p)
		if err != nil {
			return nil, err
		}
		if out == nil {
			out = map[string]string{}
		}
		for k, v := range m {
			out[k] = v
		}
	}
	fl, err := parseKV(flags, "--env")
	if err != nil {
		return nil, err
	}
	if out == nil {
		return fl, nil
	}
	for k, v := range fl {
		out[k] = v
	}
	return out, nil
}
