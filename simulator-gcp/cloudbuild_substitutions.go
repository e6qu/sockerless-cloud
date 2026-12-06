package main

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The rules of cloudbuild-substitutions.md.gz and cloudbuild-bash-substitutions.md.gz.
const (
	cbMaxSubstitutions          = 200
	cbMaxSubstitutionKeyBytes   = 100
	cbMaxSubstitutionValueBytes = 4000
)

var cbUserSubstitutionKey = regexp.MustCompile(`^_[A-Z0-9_]+$`)

// cbCallerBuiltins are the built-in substitutions a caller may set itself.
var cbCallerBuiltins = []string{
	"TRIGGER_NAME", "COMMIT_SHA", "REVISION_ID", "SHORT_SHA", "REPO_NAME", "REPO_FULL_NAME",
	"BRANCH_NAME", "TAG_NAME", "REF_NAME", "TRIGGER_BUILD_CONFIG_PATH", "SERVICE_ACCOUNT_EMAIL", "SERVICE_ACCOUNT",
}

// cbEmptyBuiltins hold an empty string even under MUST_MATCH.
var cbEmptyBuiltins = []string{"REPO_NAME", "REPO_FULL_NAME", "BRANCH_NAME", "TAG_NAME", "COMMIT_SHA", "SHORT_SHA"}

// cbSubstituter expands a build's templates: its steps and images.
type cbSubstituter struct {
	values map[string]string
	loose  bool
	used   map[string]bool
}

func cbOption(b Build, name string) (any, bool) {
	v, ok := b.Options[name]
	return v, ok
}

func cbOptionBool(b Build, name string) bool {
	v, _ := cbOption(b, name)
	on, _ := v.(bool)
	return on
}

// cbTriggered reports a build a trigger started: its substitutions are always
// ALLOW_LOOSE and dynamic.
func cbTriggered(b Build) bool { return b.BuildTriggerID != "" }

// cbCheckSubstitutionKeys holds the caller's substitutions to the documented
// key rules and limits.
func cbCheckSubstitutionKeys(b Build) error {
	if len(b.Substitutions) > cbMaxSubstitutions {
		return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
			"a build takes at most %d substitutions, and this one has %d", cbMaxSubstitutions, len(b.Substitutions))
	}
	for key, value := range b.Substitutions {
		switch {
		case len(key) > cbMaxSubstitutionKeyBytes:
			return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
				"substitution key %q is longer than %d bytes", key, cbMaxSubstitutionKeyBytes)
		case len(value) > cbMaxSubstitutionValueBytes:
			return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
				"the value of substitution %q is longer than %d bytes", key, cbMaxSubstitutionValueBytes)
		case !cbUserSubstitutionKey.MatchString(key) && !slices.Contains(cbCallerBuiltins, key):
			return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
				"substitution key %q is neither a built-in substitution a build may set nor a user-defined one matching _[A-Z0-9_]+", key)
		}
	}
	return nil
}

// cbNewSubstituter resolves the values a build's templates read: the default
// substitutions, those a trigger provides, and the caller's, whose values
// reference one another and apply bash parameter expansions when the build
// asks for dynamic substitutions.
func cbNewSubstituter(b Build) (*cbSubstituter, error) {
	values := map[string]string{}
	for _, name := range cbEmptyBuiltins {
		values[name] = ""
	}
	location := resourceLocation(b.Name)
	if location == "" {
		location = "global"
	}
	values["PROJECT_ID"] = b.ProjectID
	values["BUILD_ID"] = b.ID
	values["LOCATION"] = location
	if number, ok := crmProjectNumber(b.ProjectID); ok {
		values["PROJECT_NUMBER"] = number
	}
	if cbTriggered(b) {
		if trigger, ok := cbTriggers.Get(buildTriggerKey(b.ProjectID, location, b.BuildTriggerID)); ok {
			values["TRIGGER_NAME"] = trigger.Name
			values["TRIGGER_BUILD_CONFIG_PATH"] = trigger.Filename
		}
		if account, err := cloudBuildServiceAccount(b); err == nil {
			values["SERVICE_ACCOUNT_EMAIL"] = account
			values["SERVICE_ACCOUNT"] = "projects/" + b.ProjectID + "/serviceAccounts/" + account
		}
	}
	dynamic := cbTriggered(b) || cbOptionBool(b, "dynamicSubstitutions")
	if dynamic {
		resolved, err := cbResolveDynamic(b.Substitutions, values)
		if err != nil {
			return nil, err
		}
		for k, v := range resolved {
			values[k] = v
		}
	} else {
		for k, v := range b.Substitutions {
			values[k] = v
		}
	}
	if cbTriggered(b) {
		commit := values["COMMIT_SHA"]
		if _, set := b.Substitutions["REVISION_ID"]; !set {
			values["REVISION_ID"] = commit
		}
		if _, set := b.Substitutions["SHORT_SHA"]; !set {
			values["SHORT_SHA"] = commit[:min(7, len(commit))]
		}
		if _, set := b.Substitutions["REF_NAME"]; !set {
			values["REF_NAME"] = values["BRANCH_NAME"] + values["TAG_NAME"]
		}
	}
	loose := cbTriggered(b)
	// The Go client's REST transport sends the enum's number, ALLOW_LOOSE = 1;
	// gcloud sends its name.
	switch v, _ := cbOption(b, "substitutionOption"); v {
	case "ALLOW_LOOSE", float64(1):
		loose = true
	}
	return &cbSubstituter{values: values, loose: loose, used: map[string]bool{}}, nil
}

// expand replaces $NAME and ${NAME} with the substitution's value and $$ with
// $.
func (s *cbSubstituter) expand(template string) (string, error) {
	var out strings.Builder
	for i := 0; i < len(template); i++ {
		c := template[i]
		if c != '$' || i+1 == len(template) {
			out.WriteByte(c)
			continue
		}
		next := template[i+1]
		var name string
		switch {
		case next == '$':
			out.WriteByte('$')
			i++
			continue
		case next == '{':
			end := strings.IndexByte(template[i+2:], '}')
			if end < 0 {
				out.WriteByte(c)
				continue
			}
			name = template[i+2 : i+2+end]
			i += 2 + end
		case next == '_' || isASCIILetter(next):
			j := i + 1
			for j < len(template) && (template[j] == '_' || isASCIILetter(template[j]) || isASCIIDigit(template[j])) {
				j++
			}
			name = template[i+1 : j]
			i = j - 1
		default:
			out.WriteByte(c)
			continue
		}
		value, ok := s.values[name]
		if !ok && !s.loose {
			if strings.HasPrefix(name, "_") {
				return "", fmt.Errorf("key in the template %q is not matched in the substitution data", name)
			}
			return "", fmt.Errorf("key in the template %q is not a valid built-in substitution", name)
		}
		s.used[name] = true
		out.WriteString(value)
	}
	return out.String(), nil
}

// checkUnused refuses, under MUST_MATCH, a user-defined substitution no
// template read.
func (s *cbSubstituter) checkUnused(b Build) error {
	if s.loose {
		return nil
	}
	for _, key := range slices.Sorted(maps.Keys(b.Substitutions)) {
		if strings.HasPrefix(key, "_") && !s.used[key] {
			return fmt.Errorf("key %q in the substitution data is not matched in the template", key)
		}
	}
	return nil
}

// env is the substitutions as KEY=VALUE, sorted, for a step that maps them
// into its environment.
func (s *cbSubstituter) env() []string {
	out := make([]string, 0, len(s.values))
	for _, k := range slices.Sorted(maps.Keys(s.values)) {
		out = append(out, k+"="+s.values[k])
	}
	return out
}

// cbSubstitutedBuild expands every template of the build, its steps' and its
// images', and refuses a template whose substitution is missing or, under
// MUST_MATCH, a user-defined substitution nothing reads.
func cbSubstitutedBuild(b Build) (Build, *cbSubstituter, error) {
	s, err := cbNewSubstituter(b)
	if err != nil {
		return b, nil, err
	}
	expandAll := func(items []string) ([]string, error) {
		if items == nil {
			return nil, nil
		}
		out := make([]string, len(items))
		for i, item := range items {
			if out[i], err = s.expand(item); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	steps := make([]*BuildStep, len(b.Steps))
	for i, step := range b.Steps {
		if step == nil {
			continue
		}
		expanded := *step
		for _, field := range []*string{&expanded.Name, &expanded.Dir, &expanded.Entrypoint, &expanded.ID, &expanded.Timeout} {
			if *field, err = s.expand(*field); err != nil {
				return b, nil, err
			}
		}
		for _, list := range []*[]string{&expanded.Args, &expanded.Env, &expanded.WaitFor, &expanded.SecretEnv} {
			if *list, err = expandAll(*list); err != nil {
				return b, nil, err
			}
		}
		steps[i] = &expanded
		if automap := cbOptionBool(b, "automapSubstitutions"); (step.AutomapSubstitutions == nil && automap) ||
			(step.AutomapSubstitutions != nil && *step.AutomapSubstitutions) {
			for key := range b.Substitutions {
				s.used[key] = true
			}
		}
	}
	images, err := expandAll(b.Images)
	if err != nil {
		return b, nil, err
	}
	if err := s.checkUnused(b); err != nil {
		return b, nil, err
	}
	b.Steps = steps
	b.Images = images
	return b, s, nil
}

// cbResolveDynamic gives each caller substitution its value once the
// references and bash parameter expansions in it are applied, in whatever
// order the references require.
func cbResolveDynamic(subs map[string]string, builtins map[string]string) (map[string]string, error) {
	resolved := map[string]string{}
	resolving := map[string]bool{}
	var lookup func(name string) (string, bool, error)
	lookup = func(name string) (string, bool, error) {
		if v, ok := resolved[name]; ok {
			return v, true, nil
		}
		raw, ok := subs[name]
		if !ok {
			v, ok := builtins[name]
			return v, ok, nil
		}
		if resolving[name] {
			return "", false, fmt.Errorf("substitution %q refers to itself", name)
		}
		resolving[name] = true
		v, err := cbExpandDynamic(raw, lookup)
		delete(resolving, name)
		if err != nil {
			return "", false, err
		}
		resolved[name] = v
		return v, true, nil
	}
	for name := range subs {
		if _, _, err := lookup(name); err != nil {
			return nil, err
		}
	}
	return resolved, nil
}

// cbExpandDynamic applies $NAME, ${NAME} and the bash parameter expansions
// cloudbuild-bash-substitutions.md.gz lists to a substitution's value. An
// unknown name expands to the empty string.
func cbExpandDynamic(value string, lookup func(string) (string, bool, error)) (string, error) {
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c != '$' || i+1 == len(value) {
			out.WriteByte(c)
			continue
		}
		next := value[i+1]
		switch {
		case next == '$':
			out.WriteByte('$')
			i++
		case next == '{':
			end := cbClosingBrace(value, i+2)
			if end < 0 {
				out.WriteByte(c)
				continue
			}
			expanded, err := cbBashExpansion(value[i+2:end], lookup)
			if err != nil {
				return "", err
			}
			out.WriteString(expanded)
			i = end
		case next == '_' || isASCIILetter(next):
			j := i + 1
			for j < len(value) && (value[j] == '_' || isASCIILetter(value[j]) || isASCIIDigit(value[j])) {
				j++
			}
			v, _, err := lookup(value[i+1 : j])
			if err != nil {
				return "", err
			}
			out.WriteString(v)
			i = j - 1
		default:
			out.WriteByte(c)
		}
	}
	return out.String(), nil
}

func cbClosingBrace(s string, from int) int {
	for i := from; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '}':
			return i
		}
	}
	return -1
}

// cbBashExpansion evaluates the inside of one ${...}.
func cbBashExpansion(expr string, lookup func(string) (string, bool, error)) (string, error) {
	length := strings.HasPrefix(expr, "#")
	if length {
		expr = expr[1:]
	}
	// The page writes ${$BRANCH_NAME,,} for a built-in.
	expr = strings.TrimPrefix(expr, "$")
	n := 0
	for n < len(expr) && (expr[n] == '_' || isASCIILetter(expr[n]) || isASCIIDigit(expr[n])) {
		n++
	}
	if n == 0 {
		return "", fmt.Errorf("substitution expression ${%s} names no variable", expr)
	}
	value, defined, err := lookup(expr[:n])
	if err != nil {
		return "", err
	}
	op := expr[n:]
	if length {
		if op != "" {
			return "", fmt.Errorf("substitution expression ${#%s} is not a supported bash parameter expansion", expr)
		}
		return strconv.Itoa(utf8.RuneCountInString(value)), nil
	}
	switch {
	case op == "":
		return value, nil
	case op == "^":
		return cbMapFirst(value, unicode.ToUpper), nil
	case op == "^^":
		return strings.ToUpper(value), nil
	case op == ",":
		return cbMapFirst(value, unicode.ToLower), nil
	case op == ",,":
		return strings.ToLower(value), nil
	case strings.HasPrefix(op, ":-"), strings.HasPrefix(op, ":="):
		if !defined {
			return op[2:], nil
		}
		return value, nil
	case strings.HasPrefix(op, "="):
		if !defined {
			return op[1:], nil
		}
		return value, nil
	case strings.HasPrefix(op, ":"):
		return cbSlice(value, op[1:])
	case strings.HasPrefix(op, "//"):
		return cbReplace(value, op[2:], true, "")
	case strings.HasPrefix(op, "/#"):
		return cbReplace(value, op[2:], false, "#")
	case strings.HasPrefix(op, "/%"):
		return cbReplace(value, op[2:], false, "%")
	case strings.HasPrefix(op, "/"):
		return cbReplace(value, op[1:], false, "")
	case strings.HasPrefix(op, "##"):
		return cbTrim(value, op[2:], true, true)
	case strings.HasPrefix(op, "#"):
		return cbTrim(value, op[1:], true, false)
	case strings.HasPrefix(op, "%%"):
		return cbTrim(value, op[2:], false, true)
	case strings.HasPrefix(op, "%"):
		return cbTrim(value, op[1:], false, false)
	}
	return "", fmt.Errorf("substitution expression ${%s} is not a supported bash parameter expansion", expr)
}

func cbMapFirst(s string, f func(rune) rune) string {
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError {
		return s
	}
	return string(f(r)) + s[size:]
}

func cbSlice(value, spec string) (string, error) {
	positionText, lengthText, hasLength := strings.Cut(spec, ":")
	runes := []rune(value)
	position, err := strconv.Atoi(strings.TrimSpace(positionText))
	if err != nil {
		return "", fmt.Errorf("substitution slice position %q is not a number", positionText)
	}
	if position < 0 {
		position = max(0, len(runes)+position)
	}
	position = min(position, len(runes))
	end := len(runes)
	if hasLength {
		length, err := strconv.Atoi(strings.TrimSpace(lengthText))
		if err != nil {
			return "", fmt.Errorf("substitution slice length %q is not a number", lengthText)
		}
		if length < 0 {
			end = max(position, len(runes)+length)
		} else {
			end = min(len(runes), position+length)
		}
	}
	return string(runes[position:end]), nil
}

// cbPattern compiles a bash expansion pattern: * and ? match alphanumeric
// characters, [...] a class, \c the character c, and anything else itself.
func cbPattern(pattern string, greedy bool) (*regexp.Regexp, error) {
	var re strings.Builder
	star := "[A-Za-z0-9]*?"
	if greedy {
		star = "[A-Za-z0-9]*"
	}
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; c {
		case '*':
			re.WriteString(star)
		case '?':
			re.WriteString("[A-Za-z0-9]")
		case '\\':
			if i+1 < len(pattern) {
				i++
				re.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
			}
		case '[':
			end := strings.IndexByte(pattern[i+1:], ']')
			if end < 0 {
				return nil, fmt.Errorf("substitution pattern %q has an unclosed [", pattern)
			}
			class := pattern[i+1 : i+1+end]
			negate := strings.HasPrefix(class, "^")
			class = strings.TrimPrefix(class, "^")
			re.WriteByte('[')
			if negate {
				re.WriteByte('^')
			}
			re.WriteString(strings.ReplaceAll(class, `\`, `\\`))
			re.WriteByte(']')
			i += 1 + end
		default:
			re.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return regexp.Compile(re.String())
}

func cbTrim(value, pattern string, prefix, longest bool) (string, error) {
	unanchored, err := cbPattern(pattern, true)
	if err != nil {
		return "", err
	}
	re := regexp.MustCompile("^(?:" + unanchored.String() + ")$")
	best := -1
	if prefix {
		for i := 0; i <= len(value); i++ {
			if re.MatchString(value[:i]) {
				best = i
				if !longest {
					break
				}
			}
		}
		if best < 0 {
			return value, nil
		}
		return value[best:], nil
	}
	for i := len(value); i >= 0; i-- {
		if re.MatchString(value[i:]) {
			best = i
			if !longest {
				break
			}
		}
	}
	if best < 0 {
		return value, nil
	}
	return value[:best], nil
}

// cbReplace serves ${var/sub/rep}, ${var//sub/rep}, ${var/#sub/rep} and
// ${var/%sub/rep}.
func cbReplace(value, spec string, all bool, anchor string) (string, error) {
	pattern, replacement := spec, ""
	for i := 0; i < len(spec); i++ {
		if spec[i] == '\\' {
			i++
			continue
		}
		if spec[i] == '/' {
			pattern, replacement = spec[:i], spec[i+1:]
			break
		}
	}
	re, err := cbPattern(pattern, true)
	if err != nil {
		return "", err
	}
	switch anchor {
	case "#":
		anchored := regexp.MustCompile("^(?:" + re.String() + ")")
		if loc := anchored.FindStringIndex(value); loc != nil {
			return replacement + value[loc[1]:], nil
		}
		return value, nil
	case "%":
		anchored := regexp.MustCompile("(?:" + re.String() + ")$")
		if loc := anchored.FindStringIndex(value); loc != nil {
			return value[:loc[0]] + replacement, nil
		}
		return value, nil
	}
	if all {
		return re.ReplaceAllLiteralString(value, replacement), nil
	}
	if loc := re.FindStringIndex(value); loc != nil {
		return value[:loc[0]] + replacement + value[loc[1]:], nil
	}
	return value, nil
}

func isASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isASCIIDigit(c byte) bool  { return c >= '0' && c <= '9' }
