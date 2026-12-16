package velocity

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// javaRegexp compiles a java.util.regex pattern for Go's RE2 engine. whole
// anchors it at both ends, as String.matches requires. A construct RE2
// lacks, such as a backreference or a lookaround, fails with the
// PatternSyntaxException Java would not throw, rather than matching
// differently.
func (s *state) javaRegexp(pattern string, whole bool) (*regexp.Regexp, error) {
	key := pattern
	if whole {
		key = "\x00" + pattern
	}
	if re, ok := s.regexps[key]; ok {
		return re, nil
	}
	tr, err := translateJavaRegex(pattern)
	if err == nil {
		if whole {
			tr = `\A(?:` + tr + `)\z`
		}
		var re *regexp.Regexp
		if re, err = regexp.Compile(tr); err == nil {
			if s.regexps == nil {
				s.regexps = map[string]*regexp.Regexp{}
			}
			s.regexps[key] = re
			return re, nil
		}
	}
	return nil, fmt.Errorf("java.util.regex.PatternSyntaxException: %v in pattern %q", err, pattern)
}

var posixClasses = map[string]string{
	"Lower": "lower", "Upper": "upper", "ASCII": "ascii", "Alpha": "alpha", "Digit": "digit",
	"Alnum": "alnum", "Punct": "punct", "Graph": "graph", "Print": "print", "Blank": "blank",
	"Cntrl": "cntrl", "XDigit": "xdigit", "Space": "space",
}

const (
	horizontalSpace = ` \t\x{A0}\x{1680}\x{180E}\x{2000}-\x{200A}\x{202F}\x{205F}\x{3000}`
	verticalSpace   = `\n\x0B\f\r\x{85}\x{2028}\x{2029}`
	// javaSpace is Java's \s, which unlike RE2's includes the vertical tab.
	javaSpace = `\t\n\x0B\f\r `
)

// translateJavaRegex rewrites the parts of Java's regex syntax that RE2
// spells differently or reads differently, and rejects the ones RE2 would
// accept with another meaning: a nested character class and && class
// intersection.
func translateJavaRegex(p string) (string, error) {
	var b strings.Builder
	inClass := false
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '\\':
			if i+1 >= len(p) {
				return "", errors.New("unexpected internal error: the pattern ends in a backslash")
			}
			next, err := translateEscape(&b, p, i+1, inClass)
			if err != nil {
				return "", err
			}
			i = next
		case c == '[':
			if inClass {
				return "", errors.New("nested character classes are not supported")
			}
			inClass = true
			b.WriteByte('[')
			if i+1 < len(p) && p[i+1] == '^' {
				b.WriteByte('^')
				i++
			}
			if i+1 < len(p) && p[i+1] == ']' {
				b.WriteString(`\]`)
				i++
			}
		case c == ']' && inClass:
			inClass = false
			b.WriteByte(']')
		case c == '&' && inClass && i+1 < len(p) && p[i+1] == '&':
			return "", errors.New("character class intersection (&&) is not supported")
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), nil
}

// translateEscape writes the translation of the escape whose letter is at
// p[i] and returns the index of the escape's last byte.
func translateEscape(b *strings.Builder, p string, i int, inClass bool) (int, error) {
	c := p[i]
	class := func(body string, negate bool) error {
		switch {
		case !inClass && !negate:
			b.WriteString("[" + body + "]")
		case !inClass:
			b.WriteString("[^" + body + "]")
		case !negate:
			b.WriteString(body)
		default:
			return fmt.Errorf(`\%c inside a character class is not supported`, c)
		}
		return nil
	}
	switch c {
	case 'Q':
		lit, next := p[i+1:], len(p)-1
		if end := strings.Index(lit, `\E`); end >= 0 {
			lit, next = lit[:end], i+end+2
		}
		for _, r := range lit {
			if r < utf8.RuneSelf && strings.ContainsRune(`\.+*?()|[]{}^$-&`, r) {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		return next, nil
	case 'p', 'P':
		var name string
		next := i + 1
		switch {
		case next < len(p) && p[next] == '{':
			end := strings.IndexByte(p[next:], '}')
			if end < 0 {
				return 0, errors.New("unclosed character family")
			}
			name, next = p[next+1:next+end], next+end
		case next < len(p):
			name = p[next : next+1]
		default:
			return 0, errors.New("unknown character property")
		}
		if posix, ok := posixClasses[name]; ok {
			if c == 'P' {
				posix = "^" + posix
			}
			if inClass {
				b.WriteString("[:" + posix + ":]")
			} else {
				b.WriteString("[[:" + posix + ":]]")
			}
			return next, nil
		}
		fmt.Fprintf(b, `\%c{%s}`, c, strings.TrimPrefix(name, "Is"))
		return next, nil
	case 'h', 'H':
		return i, class(horizontalSpace, c == 'H')
	case 'v', 'V':
		return i, class(verticalSpace, c == 'V')
	case 's', 'S':
		return i, class(javaSpace, c == 'S')
	case 'R':
		if inClass {
			return 0, errors.New(`\R inside a character class is not supported`)
		}
		b.WriteString(`(?:\r\n|[` + verticalSpace + `])`)
		return i, nil
	case 'e':
		b.WriteString(`\x1B`)
		return i, nil
	case 'u':
		if i+5 > len(p) {
			return 0, errors.New(`illegal Unicode escape sequence`)
		}
		code, err := strconv.ParseUint(p[i+1:i+5], 16, 16)
		if err != nil {
			return 0, errors.New(`illegal Unicode escape sequence`)
		}
		fmt.Fprintf(b, `\x{%X}`, code)
		return i + 4, nil
	case '0':
		j := i + 1
		for j < len(p) && j < i+4 && '0' <= p[j] && p[j] <= '7' {
			j++
		}
		if j == i+4 && p[i+1] > '3' {
			j--
		}
		if j == i+1 {
			return 0, errors.New("illegal octal escape sequence")
		}
		code, err := strconv.ParseUint(p[i+1:j], 8, 16)
		if err != nil {
			return 0, errors.New("illegal octal escape sequence")
		}
		fmt.Fprintf(b, `\x{%X}`, code)
		return j - 1, nil
	case 'c':
		if i+1 >= len(p) {
			return 0, errors.New("illegal control escape sequence")
		}
		fmt.Fprintf(b, `\x{%X}`, p[i+1]^64)
		return i + 1, nil
	}
	if c >= utf8.RuneSelf {
		r, size := utf8.DecodeRuneInString(p[i:])
		b.WriteRune(r)
		return i + size - 1, nil
	}
	b.WriteByte('\\')
	b.WriteByte(c)
	return i, nil
}

// javaReplace is Matcher.replaceAll and replaceFirst: $n and ${name} insert
// a group, a backslash takes the next character literally, and the
// replacement is only read when a match occurs.
func javaReplace(re *regexp.Regexp, input, repl string, all bool) (string, error) {
	n := 1
	if all {
		n = -1
	}
	matches := re.FindAllStringSubmatchIndex(input, n)
	if len(matches) == 0 {
		return input, nil
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		b.WriteString(input[last:m[0]])
		if err := appendReplacement(&b, re, input, m, repl); err != nil {
			return "", err
		}
		last = m[1]
		if b.Len() > maxOutput {
			return "", errOutputTooLarge
		}
	}
	b.WriteString(input[last:])
	return b.String(), nil
}

func appendReplacement(b *strings.Builder, re *regexp.Regexp, input string, m []int, repl string) error {
	groups := re.NumSubexp()
	for i := 0; i < len(repl); {
		switch c := repl[i]; c {
		case '\\':
			i++
			if i >= len(repl) {
				return errors.New("java.lang.IllegalArgumentException: character to be escaped is missing")
			}
			_, size := utf8.DecodeRuneInString(repl[i:])
			b.WriteString(repl[i : i+size])
			i += size
		case '$':
			i++
			if i >= len(repl) {
				return errors.New("java.lang.IllegalArgumentException: Illegal group reference: group index is missing")
			}
			var g int
			if repl[i] == '{' {
				end := strings.IndexByte(repl[i:], '}')
				if end < 0 {
					return errors.New("java.lang.IllegalArgumentException: named capturing group is missing trailing '}'")
				}
				name := repl[i+1 : i+end]
				if name == "" {
					return errors.New("java.lang.IllegalArgumentException: named capturing group has 0 length name")
				}
				if g = re.SubexpIndex(name); g < 0 {
					return fmt.Errorf("java.lang.IllegalArgumentException: No group with name {%s}", name)
				}
				i += end + 1
			} else {
				if !isDigit(repl[i]) {
					return errors.New("java.lang.IllegalArgumentException: Illegal group reference")
				}
				g = int(repl[i] - '0')
				i++
				for i < len(repl) && isDigit(repl[i]) {
					next := g*10 + int(repl[i]-'0')
					if next > groups {
						break
					}
					g = next
					i++
				}
				if g > groups {
					return fmt.Errorf("java.lang.IndexOutOfBoundsException: No group %d", g)
				}
			}
			if m[2*g] >= 0 {
				b.WriteString(input[m[2*g]:m[2*g+1]])
			}
		default:
			b.WriteByte(c)
			i++
		}
	}
	return nil
}

// javaSplit is Pattern.split as Java 8 runs it: a zero-width match at the
// start yields no leading empty string, and a limit of zero drops trailing
// empty strings.
func javaSplit(re *regexp.Regexp, input string, limit int) []string {
	limited := limit > 0
	var parts []string
	index := 0
	for _, m := range re.FindAllStringIndex(input, -1) {
		if !limited || len(parts) < limit-1 {
			if index == 0 && m[0] == 0 && m[1] == 0 {
				continue
			}
			parts = append(parts, input[index:m[0]])
			index = m[1]
		} else if len(parts) == limit-1 {
			parts = append(parts, input[index:])
			index = m[1]
		}
	}
	if index == 0 {
		return []string{input}
	}
	if !limited || len(parts) < limit {
		parts = append(parts, input[index:])
	}
	if limit == 0 {
		for len(parts) > 0 && parts[len(parts)-1] == "" {
			parts = parts[:len(parts)-1]
		}
	}
	return parts
}
