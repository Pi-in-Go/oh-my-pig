package shell

import (
	"strings"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/search"
)

// checkRgCommandFlags scans top-level shell commands in command and rejects
// grep-style `-rn`/`-nr` flag clusters on `rg`/`ripgrep`, matching upstream
// crates/builtins/src/rg.rs:2297 (`refuse_grep_recursion`).
func checkRgCommandFlags(command string) error {
	tokens := lexShellCommand(command)
	var cmdWords []string
	flush := func() error {
		if len(cmdWords) == 0 {
			return nil
		}
		err := checkRgSegmentWords(cmdWords)
		cmdWords = cmdWords[:0]
		return err
	}
	inComment := false
	inRedirTarget := false
	for _, tok := range tokens {
		if tok.isSeparator {
			if strings.ContainsRune(tok.raw, '\n') {
				inComment = false
			}
			if !inComment && strings.ContainsAny(tok.raw, "\n;&|()") {
				if err := flush(); err != nil {
					return err
				}
				inRedirTarget = false
			}
			continue
		}
		if inComment {
			continue
		}
		if len(cmdWords) == 0 && strings.HasPrefix(tok.raw, "#") {
			inComment = true
			continue
		}
		if inRedirTarget {
			inRedirTarget = false
			continue
		}
		if tok.raw == "<" || tok.raw == ">" || tok.raw == ">>" || tok.raw == "<<" || tok.raw == "<<<" || tok.raw == "2>" || tok.raw == "&>" || tok.raw == "1>" {
			inRedirTarget = true
			continue
		}
		if strings.HasPrefix(tok.raw, ">") || strings.HasPrefix(tok.raw, "<") || strings.HasPrefix(tok.raw, "2>") || strings.HasPrefix(tok.raw, "1>") {
			continue
		}
		cmdWords = append(cmdWords, tok.value)
	}
	if inComment {
		return nil
	}
	return flush()
}

func checkRgSegmentWords(words []string) error {
	idx := 0
	for idx < len(words) {
		w := words[idx]
		if shellAssignmentRE.MatchString(w) {
			idx++
			continue
		}
		base := policyCommandBasename(w)
		switch base {
		case "command", "nohup", "time", "!":
			idx++
			continue
		case "env":
			idx++
			for idx < len(words) {
				if words[idx] == "-i" || words[idx] == "--ignore-environment" || shellAssignmentRE.MatchString(words[idx]) {
					idx++
					continue
				}
				if (words[idx] == "-u" || words[idx] == "-C" || words[idx] == "--unset" || words[idx] == "--chdir") && idx+1 < len(words) {
					idx += 2
					continue
				}
				break
			}
			continue
		}
		if base == "rg" || base == "ripgrep" {
			return search.ValidateRgArgs(words[idx:])
		}
		return nil
	}
	return nil
}
