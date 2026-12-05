package daemon

import "regexp"

// Redaction patterns for credentials people commonly paste into commands and
// logs. They are off by default: a security setting that rewrites output must
// be visible and deliberate, not a surprise that changes what a command
// printed.
var (
	// Authorization: Bearer <token>
	bearerTokenRE = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{8,}`)
	// AWS access key ids: AKIA... / ASIA... and the other prefixes AWS uses.
	awsAccessKeyRE = regexp.MustCompile(`\b(?:AKIA|ASIA|AGPA|AIDA|AROA|AIPA|ANPA|ANVA|ASCA)[0-9A-Z]{16}\b`)
	// AWS secret keys appear as a key/value pair or in env-style exports.
	awsSecretKeyRE = regexp.MustCompile(`(?i)\b(?:aws_secret_access_key|aws_secret_key|secret_access_key)\b\s*[:=]\s*["']?[A-Za-z0-9/+=]{16,}["']?`)
)

// redactTokenPatterns masks the token shapes recognised by F5.4.2. Literal
// secrets from the vault are replaced separately, before this runs.
func redactTokenPatterns(in string) string {
	if in == "" {
		return in
	}
	in = bearerTokenRE.ReplaceAllString(in, "Bearer ***")
	in = awsAccessKeyRE.ReplaceAllStringFunc(in, func(m string) string {
		// Keep the four-letter prefix so an operator can still tell which
		// kind of AWS credential leaked.
		return m[:4] + "****************"
	})
	in = awsSecretKeyRE.ReplaceAllString(in, "aws_secret_access_key=***")
	return in
}
