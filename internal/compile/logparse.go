package compile

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/begbeglatex/begbeglatex/internal/events"
)

const (
	levelError   = "error"
	levelWarning = "warning"
	levelInfo    = "info"
)

// texWrapWidth is TeX's default max_print_line; longer log lines are hard-wrapped at it.
const texWrapWidth = 79

var (
	reContextLine = regexp.MustCompile(`^l\.(\d+)`)
	reFileLine    = regexp.MustCompile(`^(.+?):(\d+): (.+)$`)
	reWarning     = regexp.MustCompile(`^(LaTeX|LaTeX Font|Package (\S+)|Class (\S+)|pdfTeX) Warning: (.*)$`)
	reInputLine   = regexp.MustCompile(`on input line (\d+)`)
	reBadbox      = regexp.MustCompile(`^(Over|Under)full \\[hv]box .*?(?:at lines? (\d+)|detected at line (\d+)|has occurred while \\output is active)`)
	reConsole     = regexp.MustCompile(`^(error|warning): (.+?):(\d+): (.*)$`)
	// An empty \usepackage{} or \input{} makes TeX report a missing file named "" or ".".
	reNoFileName = regexp.MustCompile("[Ff]ile `\\.?' not found")
)

// parseTeXLog extracts errors, warnings and badboxes from a TeX log, in both the classic
// "! message ... l.N" form and the -file-line-error form. File names are as TeX printed
// them. prefixes are absolute directories whose names may contain spaces; a file name
// starting with one of them is read past the spaces.
func parseTeXLog(log string, prefixes []string) []LogEntry {
	lines := unwrapLog(log)
	var (
		out   []LogEntry
		stack []string
	)
	current := func() string {
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i] != "" {
				return stack[i]
			}
		}
		return ""
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(line, "! ") {
			ln, next := errorContext(lines, i)
			out = append(out, LogEntry{Level: levelError, File: current(), Line: ln, Message: strings.TrimSpace(line[2:])})
			i = next
			continue
		}
		if m := reFileLine.FindStringSubmatch(line); m != nil && looksLikeFile(m[1]) {
			n, _ := strconv.Atoi(m[2])
			_, next := errorContext(lines, i)
			out = append(out, LogEntry{Level: levelError, File: m[1], Line: n, Message: strings.TrimSpace(m[3])})
			i = next
			continue
		}
		if m := reWarning.FindStringSubmatch(line); m != nil {
			msg, next := warningText(lines, i, m)
			level := levelWarning
			if m[1] == "LaTeX Font" {
				level = levelInfo
			}
			e := LogEntry{Level: level, File: current(), Message: msg}
			if lm := reInputLine.FindStringSubmatch(msg); lm != nil {
				e.Line, _ = strconv.Atoi(lm[1])
			}
			out = append(out, e)
			i = next
			continue
		}
		if m := reBadbox.FindStringSubmatch(line); m != nil {
			level := levelWarning
			if m[1] == "Under" {
				level = levelInfo
			}
			e := LogEntry{Level: level, File: current(), Message: strings.TrimSpace(line)}
			if m[2] != "" {
				e.Line, _ = strconv.Atoi(m[2])
			} else if m[3] != "" {
				e.Line, _ = strconv.Atoi(m[3])
			}
			out = append(out, e)
			// The box dump that follows quotes document text, whose parentheses would
			// corrupt the file stack.
			for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
				i++
			}
			continue
		}
		stack = scanFiles(line, stack, prefixes)
	}
	return dedupe(cleanEntries(out))
}

// cleanEntries tidies messages and drops entries about a file with no name.
func cleanEntries(entries []LogEntry) []LogEntry {
	out := entries[:0]
	for _, e := range entries {
		e.Message = cleanMessage(e.Message)
		if reNoFileName.MatchString(e.Message) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// cleanMessage collapses a doubled final period: LaTeX appends its own to messages that
// already end in one ("File `x.sty' not found..").
func cleanMessage(msg string) string {
	if strings.HasSuffix(msg, "..") && !strings.HasSuffix(msg, "...") {
		return msg[:len(msg)-1]
	}
	return msg
}

// unwrapLog splits the log into lines and joins lines TeX broke at texWrapWidth.
func unwrapLog(log string) []string {
	raw := strings.Split(strings.ReplaceAll(log, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(raw))
	var b strings.Builder
	for _, l := range raw {
		b.WriteString(l)
		if len(l) == texWrapWidth {
			continue
		}
		out = append(out, b.String())
		b.Reset()
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// errorContext finds the "l.N" line of the error starting at lines[i] and returns N and the
// index of the last line belonging to the error, so its quoted source is not scanned.
func errorContext(lines []string, i int) (int, int) {
	for j := i + 1; j < len(lines) && j <= i+20; j++ {
		if strings.HasPrefix(lines[j], "! ") || reFileLine.MatchString(lines[j]) && j > i+1 {
			break
		}
		if m := reContextLine.FindStringSubmatch(lines[j]); m != nil {
			n, _ := strconv.Atoi(m[1])
			end := j
			if j+1 < len(lines) {
				end = j + 1
			}
			// Skip TeX's help text, which runs to the next empty line.
			for end+1 < len(lines) && strings.TrimSpace(lines[end+1]) != "" && !strings.HasPrefix(lines[end+1], "! ") {
				end++
			}
			return n, end
		}
	}
	return 0, i
}

// warningText joins a warning with its continuation lines: package warnings indent them
// behind "(pkgname)", LaTeX warnings run to the next empty line.
func warningText(lines []string, i int, m []string) (string, int) {
	parts := []string{strings.TrimSpace(m[0])}
	pkg := m[2]
	switch {
	case pkg == "" && m[1] == "LaTeX Font":
		pkg = "Font"
	case pkg == "":
		pkg = m[3]
	}
	j := i + 1
	for ; j < len(lines) && j <= i+10; j++ {
		l := lines[j]
		if strings.TrimSpace(l) == "" {
			break
		}
		if pkg != "" && strings.HasPrefix(l, "("+pkg+")") {
			parts = append(parts, strings.TrimSpace(strings.TrimPrefix(l, "("+pkg+")")))
			continue
		}
		if pkg == "" && !strings.HasPrefix(l, "(") && !strings.HasPrefix(l, ")") && !strings.Contains(l, "Warning:") {
			parts = append(parts, strings.TrimSpace(l))
			continue
		}
		break
	}
	return strings.Join(parts, " "), j - 1
}

// scanFiles tracks the stack of open files: TeX prints "(name" when it opens a file and ")"
// when it closes one. Parentheses that are not file names push an empty marker so that the
// matching ")" pops the right entry.
func scanFiles(line string, stack []string, prefixes []string) []string {
	for k := 0; k < len(line); k++ {
		switch line[k] {
		case '(':
			name, n := readFileName(line[k+1:], prefixes)
			if !looksLikeFile(name) {
				name = ""
			}
			stack = append(stack, name)
			k += n
		case ')':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return stack
}

func readFileName(s string, prefixes []string) (string, int) {
	if strings.HasPrefix(s, `"`) {
		if end := strings.IndexByte(s[1:], '"'); end >= 0 {
			return s[1 : end+1], end + 2
		}
	}
	start := 0
	for _, p := range prefixes {
		if p != "" && strings.HasPrefix(s, p) {
			start = len(p)
			break
		}
	}
	end := start
	for end < len(s) && !strings.ContainsRune(" \t()", rune(s[end])) {
		end++
	}
	return s[:end], end
}

func looksLikeFile(name string) bool {
	if name == "" || strings.HasPrefix(name, "!") {
		return false
	}
	if c := name[0]; c >= '0' && c <= '9' {
		return false
	}
	return strings.ContainsAny(name, `./\`)
}

// parseTectonicConsole reads Tectonic's own diagnostics ("error: file:line: message" and
// failures outside TeX, such as a missing main file or a crashed engine).
func parseTectonicConsole(out string) []LogEntry {
	var entries []LogEntry
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if m := reConsole.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[3])
			entries = append(entries, LogEntry{Level: m[1], File: m[2], Line: n, Message: strings.TrimSpace(m[4])})
			continue
		}
		switch {
		case strings.HasPrefix(line, "error: "):
			entries = append(entries, LogEntry{Level: levelError, Message: strings.TrimSpace(line[len("error: "):])})
		case strings.HasPrefix(line, "warning: "):
			msg := strings.TrimSpace(line[len("warning: "):])
			// Absolute paths are how the wrapper reaches the build dir; the TeX-errors notice
			// repeats what the log already says.
			if strings.HasPrefix(msg, "accessing absolute path") || strings.HasPrefix(msg, "errors were issued by the TeX engine") {
				continue
			}
			entries = append(entries, LogEntry{Level: levelWarning, Message: msg})
		}
	}
	return cleanEntries(entries)
}

// parseBibtexLog picks the problems out of a BibTeX .blg file.
func parseBibtexLog(blg string) []LogEntry {
	var entries []LogEntry
	for _, line := range strings.Split(strings.ReplaceAll(blg, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "Warning--"):
			entries = append(entries, LogEntry{Level: levelWarning, Message: "BibTeX: " + strings.TrimPrefix(line, "Warning--")})
		case strings.HasPrefix(line, "I couldn't open"), strings.HasPrefix(line, "I found no"):
			entries = append(entries, LogEntry{Level: levelError, Message: "BibTeX: " + strings.TrimSpace(line)})
		}
	}
	return entries
}

func entryKey(e LogEntry) string {
	msg := strings.TrimSuffix(strings.TrimPrefix(e.Message, "! "), ".")
	return e.Level + "\x00" + e.File + "\x00" + strconv.Itoa(e.Line) + "\x00" + strings.Join(strings.Fields(msg), " ")
}

// mergeEntries appends the entries of extra that base does not already have.
func mergeEntries(base, extra []LogEntry) []LogEntry {
	seen := make(map[string]bool, len(base))
	for _, e := range base {
		seen[entryKey(e)] = true
	}
	for _, e := range extra {
		if k := entryKey(e); !seen[k] {
			seen[k] = true
			base = append(base, e)
		}
	}
	return base
}

func dedupe(entries []LogEntry) []LogEntry {
	return mergeEntries(nil, entries)
}

func countEntries(entries []LogEntry) events.Counts {
	var c events.Counts
	for _, e := range entries {
		switch e.Level {
		case levelError:
			c.Errors++
		case levelWarning:
			c.Warnings++
		default:
			c.Infos++
		}
	}
	return c
}
