package search

import (
	"fmt"
	"strings"
)

// upstream: crates/builtins/src/rg.rs:2279-2368 (`refuse_grep_recursion`)

// gnuGrepFlags lists GNU grep's valueless short flags: how a grep user reads the tail of `-rn`.
const gnuGrepFlags = "abcEFGHhIiLlnoPqRrsTUuVvwxyZz"

// rgShortValuedFlags lists every short flag on `rg` that consumes a value.
var rgShortValuedFlags = map[byte]bool{
	'e': true, // --regexp
	'f': true, // --file
	'E': true, // --encoding
	'm': true, // --max-count
	'g': true, // --glob
	'd': true, // --max-depth
	't': true, // --type
	'T': true, // --type-not
	'A': true, // --after-context
	'B': true, // --before-context
	'C': true, // --context
	'r': true, // --replace
	'M': true, // --max-columns
	'j': true, // --threads
}

// rgLongValuedFlags lists every long option (and alias) on `rg` that consumes a value.
var rgLongValuedFlags = map[string]bool{
	"regexp":         true,
	"file":           true,
	"engine":         true,
	"encoding":       true,
	"max-count":      true,
	"glob":           true,
	"iglob":          true,
	"ignore-file":    true,
	"max-depth":      true,
	"maxdepth":       true,
	"max-filesize":   true,
	"type":           true,
	"type-not":       true,
	"type-add":       true,
	"type-clear":     true,
	"after-context":  true,
	"before-context": true,
	"context":        true,
	"replace":        true,
	"sort":           true,
	"sortr":          true,
	"max-columns":    true,
	"color":          true,
	"colors":         true,
	"threads":        true,
	"path-separator": true,
}

func rgShortFlags(word string) (string, bool) {
	if !strings.HasPrefix(word, "-") || len(word) < 2 || word[1] == '-' {
		return "", false
	}
	return word[1:], true
}

func isGnuGrepFlagCluster(s string) bool {
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(gnuGrepFlags, s[i]) < 0 {
			return false
		}
	}
	return true
}

// ValidateRgArgs refuses `-r` clustered the way grep spells recursion (`-rn`, `-nr`).
// ripgrep reads `-r` as `--replace`, so `rg -rn pat` prints every match as `n`
// and `rg -nr pat dir` replaces with `pat` and searches for `dir`, both without
// complaint. `-r` as a word of its own, `--replace`, and a clustered `-r` whose
// replacement holds a `$` capture reference keep ripgrep's reading.
//
// `argv` includes argv[0] (the `rg` command name), matching `refuse_grep_recursion`.
func ValidateRgArgs(argv []string) error {
	if len(argv) <= 1 {
		return nil
	}
	// Most calls cluster no `r`; skip full scan.
	hasClusteredR := false
	for _, word := range argv[1:] {
		if flags, ok := rgShortFlags(word); ok && strings.IndexByte(flags, 'r') >= 0 {
			hasClusteredR = true
			break
		}
	}
	if !hasClusteredR {
		return nil
	}

	words := argv[1:]
	for i := 0; i < len(words); i++ {
		word := words[i]
		if word == "--" {
			break
		}
		if strings.HasPrefix(word, "--") {
			long := word[2:]
			// A value of its own may look like `-rn` (`--regexp -rn`).
			if !strings.ContainsRune(long, '=') && rgLongValuedFlags[long] {
				i++
			}
			continue
		}
		flags, ok := rgShortFlags(word)
		if !ok {
			continue
		}
		at := -1
		for j := 0; j < len(flags); j++ {
			if rgShortValuedFlags[flags[j]] {
				at = j
				break
			}
		}
		if at < 0 {
			continue
		}
		attached := flags[at+1:]
		var value string
		hasValue := false
		if attached == "" {
			if i+1 < len(words) {
				i++
				value = words[i]
				hasValue = true
			}
		} else {
			value = attached
			hasValue = true
		}
		if !hasValue || flags[at] != 'r' {
			continue
		}
		var grepRecursion bool
		if attached == "" {
			// `-nr pat dir`: the next word was meant as the pattern.
			grepRecursion = at > 0 && !strings.ContainsRune(value, '$')
		} else {
			// `-rn`: the rest of the cluster was meant as more flags.
			grepRecursion = isGnuGrepFlagCluster(value)
		}
		if grepRecursion {
			return fmt.Errorf(
				"rg: %s: -r is --replace (here replacing each match with %q), not grep's recursive "+
					"flag; rg already searches directories recursively.\n"+
					"Drop the r, or give a replacement as a word of its own: -r TEXT or --replace=TEXT.",
				word,
				value,
			)
		}
	}
	return nil
}
