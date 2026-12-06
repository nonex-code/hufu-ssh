package prompt

import "fmt"

// MFA answers keyboard-interactive questions on the local terminal. It is used
// only by the in-process agent: the CLI client, the AI and the MCP server never
// see these values. Reading without echo is intentional even for questions the
// server marked "echo", because the common case is an OTP or password.
func MFA(host, name, instruction string, questions []string, echos []bool) ([]string, error) {
	answers := make([]string, 0, len(questions))
	for i, q := range questions {
		label := q
		if name != "" {
			label = name + ": " + q
		}
		if host != "" {
			label = fmt.Sprintf("%s (%s)", label, host)
		}
		a, err := TTYPrompt(label)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", q, err)
		}
		answers = append(answers, a)
		_ = echos[i] // read without echo regardless: the common case is an OTP
	}
	return answers, nil
}
