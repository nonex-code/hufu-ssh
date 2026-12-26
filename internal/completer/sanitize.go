package completer

import (
	"regexp"
	"strings"
)

// Credential shapes copied from internal/daemon/redact.go:12-16. They are the
// same three patterns, with the same masking, on purpose: one notion of what a
// token looks like in this program.
var (
	// Authorization: Bearer <token>
	bearerTokenRE = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{8,}`)
	// AWS access key ids: AKIA... / ASIA... and the other prefixes AWS uses.
	awsAccessKeyRE = regexp.MustCompile(`\b(?:AKIA|ASIA|AGPA|AIDA|AROA|AIPA|ANPA|ANVA|ASCA)[0-9A-Z]{16}\b`)
	// AWS secret keys appear as a key/value pair or in env-style exports.
	awsSecretKeyRE = regexp.MustCompile(`(?i)\b(?:aws_secret_access_key|aws_secret_key|secret_access_key)\b\s*[:=]\s*["']?[A-Za-z0-9/+=]{16,}["']?`)
	// key=value (or key value) pairs whose key names a credential, from the
	// original issue: the third group is what gets masked.
	keyValueSecretRE = regexp.MustCompile(`(?i)(password|passwd|pwd|token|secret|api[_-]?key|access[_-]?key|private[_-]?key)(\s*[=:]\s*|\s+)(\S+)`)
)

// Sanitize scrubs one command line before it is written to disk. It does the
// same job daemon's Server.redact (internal/daemon/server.go:657-667) does for
// output and health.RedactSnapshot (internal/health/export.go:146-158) does
// for snapshots, over the same list of literal secrets (config.Config.Secrets),
// in two layers:
//
//  1. every literal secret from the vault is replaced with ***, exactly as the
//     daemon does — this is the layer that catches a password typed on a
//     command line;
//  2. when patterns is set, credential shapes are masked: the three token
//     patterns of daemon/redact.go plus key=value pairs whose key names a
//     credential.
//
// The shapes are on by default here while the daemon leaves them off
// (HUFU_REDACT_TOKENS): this text is being written to the user's disk, not
// handed back in an answer to someone who already saw it. prefs.json's
// "sanitize": false turns the shapes off; literal secrets are always masked.
func Sanitize(text string, secrets []string, patterns bool) string {
	if text == "" {
		return text
	}
	for _, sec := range secrets {
		if sec == "" {
			continue
		}
		text = strings.ReplaceAll(text, sec, "***")
	}
	if !patterns {
		return text
	}
	text = bearerTokenRE.ReplaceAllString(text, "Bearer ***")
	text = awsAccessKeyRE.ReplaceAllStringFunc(text, func(m string) string {
		// Keep the four-letter prefix so the operator can still tell which kind
		// of AWS credential it was — same choice as the daemon's.
		return m[:4] + "****************"
	})
	text = awsSecretKeyRE.ReplaceAllString(text, "aws_secret_access_key=***")
	text = keyValueSecretRE.ReplaceAllString(text, "${1}${2}***")
	return text
}
