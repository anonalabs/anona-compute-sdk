package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// cacheMargin is how much life a cached token must have left to be reused.
// It is larger than the in-process Skew so a command that starts on a cached
// token does not see it expire halfway through.
const cacheMargin = 3 * time.Minute

// cacheEntry is one minted token on disk: the gateway JWT and identity for
// one session, and the org that was asked for when it was minted (empty means
// "the session's organization"). A different request org is a miss.
type cacheEntry struct {
	Org string    `json:"org"`
	Ex  *Exchange `json:"exchange"`
}

// tokenCache is the 0600 file next to credentials.json. It keeps at most one
// entry per session and drops expired ones on every write, so it stays small.
// Entries are keyed by a hash of the dashboard origin and session secret: the
// file never holds the secret, and a new login (a new secret) never hits an
// old entry.
type tokenCache struct{ path string }

func cacheKey(webURL, session string) string {
	sum := sha256.Sum256([]byte(webURL + "\x00" + session))
	return hex.EncodeToString(sum[:])
}

func (c tokenCache) read() map[string]cacheEntry {
	m := map[string]cacheEntry{}
	data, err := os.ReadFile(c.path)
	if err != nil || json.Unmarshal(data, &m) != nil {
		// Missing or corrupt: behave as empty. The next write replaces it.
		return map[string]cacheEntry{}
	}
	return m
}

func (c tokenCache) write(m map[string]cacheEntry) error {
	if len(m) == 0 {
		if err := os.Remove(c.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".token-cache-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), c.path)
}

// get returns the cached exchange for key when it asked for org and has more
// than cacheMargin of life left at now.
func (c tokenCache) get(key, org string, now time.Time) *Exchange {
	e, ok := c.read()[key]
	if !ok || e.Ex == nil || e.Ex.Token == "" || e.Org != org || !now.Add(cacheMargin).Before(e.Ex.ExpiresAt) {
		return nil
	}
	return e.Ex
}

func (c tokenCache) put(key, org string, ex *Exchange, now time.Time) error {
	m := c.read()
	for k, e := range m {
		if e.Ex == nil || !now.Before(e.Ex.ExpiresAt) {
			delete(m, k)
		}
	}
	m[key] = cacheEntry{Org: org, Ex: ex}
	return c.write(m)
}

func (c tokenCache) drop(key string) {
	m := c.read()
	if _, ok := m[key]; ok {
		delete(m, key)
		_ = c.write(m)
	}
}

// ClearTokenCache forgets the token cached for a session (logout). Best
// effort: a failure leaves a token that expires within 15 minutes anyway.
func ClearTokenCache(path, webURL, session string) {
	if path != "" {
		tokenCache{path}.drop(cacheKey(webURL, session))
	}
}
