package core

import (
	"fmt"
	"regexp"
	"strings"
)

var secretPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"chave privada", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY`)},
	{"token do GitHub", regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`)},
	{"chave da AWS", regexp.MustCompile(`\b(AKIA|ASIA)[A-Z0-9]{16}\b`)},
	{"chave de API", regexp.MustCompile(`\b(sk|rk|pk)[-_](ant|proj|live|test|or)[-_][A-Za-z0-9_-]{10,}|\bsk-[A-Za-z0-9]{20,}|\bAIza[A-Za-z0-9_-]{30,}`)},
	{"token do Slack", regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`)},
	{"token JWT", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}`)},
	{"senha em URL", regexp.MustCompile(`://[^/\s:@"']+:[^/\s:@"'$]{3,}@`)},
	{"senha ou token", regexp.MustCompile(`(?i)(password|passwd|senha|secret|token|api[_-]?key|credential)s?["']?\s*[:=]\s*["']?[^\s"'{}$,;]{8,}`)},
	{"acesso SSH", regexp.MustCompile(`\bssh\s[^\n]*(-i\s|[\w.-]+@[\w-]+\.[\w.-]+)`)},
}

// FindSecrets aponta as linhas que parecem ter segredos. O valor em si não
// entra na mensagem, para não ir parar no log.
func FindSecrets(data []byte) []string {
	var found []string
	for i, line := range strings.Split(string(data), "\n") {
		for _, p := range secretPatterns {
			if p.re.MatchString(line) {
				found = append(found, fmt.Sprintf("linha %d: %s", i+1, p.name))
				break
			}
		}
	}
	return found
}
