package agent

import (
	"encoding/base64"
	"net/url"
	"strings"
)

// leakWindow is the length of the key fragment that marks text as leaking it.
const (
	leakWindow    = 20
	minLeakWindow = 6
	minSecretLen  = 16
)

// leaksKey reports whether s contains a leakWindow-long fragment of key or of
// its base64 or URL-encoded forms, so provider-controlled text that echoes a
// credential is never shown or stored. Keys shorter than minSecretLen never leak.
func leaksKey(s, key string) bool {
	// Short placeholder keys (e.g. "ollama" for a local server) are not
	// secrets, and matching them would hide useful upstream diagnostics.
	if len(key) < minSecretLen || s == "" {
		return false
	}
	forms := []string{key, url.QueryEscape(key), url.PathEscape(key)}
	// Base64 of the key at each of the three byte alignments. The first four
	// output characters mix in the padding bytes and are skipped.
	for pad := range 3 {
		in := []byte(strings.Repeat("A", pad) + key)
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
			if e := strings.TrimRight(enc.EncodeToString(in), "="); len(e) > 4 {
				forms = append(forms, e[4:])
			}
		}
	}
	for _, f := range forms {
		w := min(leakWindow, len(f))
		if w < minLeakWindow {
			continue
		}
		for i := 0; i+w <= len(f); i++ {
			if strings.Contains(s, f[i:i+w]) {
				return true
			}
		}
	}
	return false
}
