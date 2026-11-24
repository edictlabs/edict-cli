// Package hook decides whether a coding agent's shell command should be
// steered to Edict instead of running locally (Inspect, agent-agnostic),
// and speaks each supported client's hook protocol through one adapter per
// client (RunClaudeCode, RunCodex, RunCursor, RunVSCode), all of which
// take the decision from Inspect.
//
// It is guidance, not a security boundary. A determined agent can always
// find a form this package does not recognise (a script file, a Makefile
// target, a variable holding the binary name). What keeps a customer's
// cloud safe is that agents hold no cloud credentials and every change goes
// through Edict's approval and execution path. The hook exists so a well
// meaning agent learns the right path the first time it reaches for aws or
// terraform, instead of failing on missing credentials and improvising.
package hook

import (
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// maxDepth bounds how deeply nested shells, substitutions and wrappers are
// followed. Real commands nest two or three levels; the bound only stops
// pathological input from recursing without end.
const maxDepth = 16

// Finding is a command the hook steers away from.
type Finding struct {
	// Tool is the infrastructure tool that would run, for example
	// "terraform".
	Tool string
	// Command is the simple command that runs it, words joined by spaces.
	Command string
}

// localForm is an invocation of a tool that never reads cloud credentials
// and never calls a cloud or cluster API, so there is nothing to steer.
type localForm struct {
	// prefix must match the tool's arguments from the first one: a global
	// flag before it (terraform -chdir=x fmt) means the form does not match
	// and the command is steered. That errs toward steering.
	prefix []string
	// exact means no arguments may follow the prefix (aws --version, but
	// not aws --version s3 ls).
	exact bool
	// require is a flag that must also be present, as --flag or --flag=true.
	require string
	// forbid lists flags that turn the form into one that contacts an API.
	forbid []string
	// onlyValues limits a flag to values that keep the form local. A bare
	// flag has the value "". Any other value, including one the hook does
	// not recognise, makes the command steered.
	onlyValues map[string][]string
}

// tools maps each steered tool to its local-only forms. Every other
// invocation of the tool, read-only ones included, is steered: Edict's
// design is that the machine an agent runs on holds no cloud credentials,
// so the agent should not need to run these tools at all. Running a tool
// with no arguments prints its usage and is local too.
var tools = map[string][]localForm{
	"aws":        {{prefix: []string{"--version"}, exact: true}, {prefix: []string{"help"}}},
	"aws-vault":  {{prefix: []string{"--version"}, exact: true}, {prefix: []string{"--help"}}},
	"terraform":  terraformLocal,
	"tofu":       terraformLocal,
	"terragrunt": {{prefix: []string{"--version"}, exact: true}, {prefix: []string{"--help"}}},
	"kubectl":    {{prefix: []string{"version"}, require: "--client"}, {prefix: []string{"help"}}},
	"helm": {
		{prefix: []string{"version"}, exact: true},
		{prefix: []string{"help"}},
		{prefix: []string{"lint"}},
		// --dry-run=server (Helm 3.13+) contacts the cluster; the bare flag,
		// client and none do not, and true/false are their legacy spellings.
		{prefix: []string{"template"}, forbid: []string{"--validate"},
			onlyValues: map[string][]string{"--dry-run": {"", "client", "none", "true", "false"}}},
	},
	"pulumi":  {{prefix: []string{"version"}, exact: true}, {prefix: []string{"help"}}},
	"cdk":     cdkLocal,
	"aws-cdk": cdkLocal,
	"gcloud":  {{prefix: []string{"version"}, exact: true}, {prefix: []string{"--version"}, exact: true}, {prefix: []string{"help"}}},
	"az":      {{prefix: []string{"version"}, exact: true}, {prefix: []string{"--version"}, exact: true}},
	"eksctl":  {{prefix: []string{"version"}, exact: true}, {prefix: []string{"help"}}},
}

var terraformLocal = []localForm{
	{prefix: []string{"version"}, exact: true},
	{prefix: []string{"-version"}, exact: true},
	{prefix: []string{"--version"}, exact: true},
	{prefix: []string{"-help"}},
	{prefix: []string{"--help"}},
	{prefix: []string{"fmt"}},
	{prefix: []string{"validate"}},
}

var cdkLocal = []localForm{
	{prefix: []string{"--version"}, exact: true},
	{prefix: []string{"version"}, exact: true},
	{prefix: []string{"--help"}},
}

// SteeredTools returns the names of the tools the hook steers, sorted, for
// help text and documentation. aws-cdk is reported as cdk.
func SteeredTools() []string {
	out := make([]string, 0, len(tools))
	for name := range tools {
		if name != "aws-cdk" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func isLocal(forms []localForm, args []string) bool {
	if len(args) == 0 {
		return true
	}
	for _, f := range forms {
		if matchesLocal(f, args) {
			return true
		}
	}
	return false
}

func matchesLocal(f localForm, args []string) bool {
	if len(args) < len(f.prefix) {
		return false
	}
	for i, p := range f.prefix {
		if args[i] != p {
			return false
		}
	}
	rest := args[len(f.prefix):]
	if f.exact && len(rest) > 0 {
		return false
	}
	if f.require != "" && !flagOn(rest, f.require, false) {
		return false
	}
	for _, fl := range f.forbid {
		if flagOn(rest, fl, true) {
			return false
		}
	}
	for fl, allowed := range f.onlyValues {
		if v, ok := flagValue(rest, fl); ok && !slices.Contains(allowed, v) {
			return false
		}
	}
	return true
}

// flagValue returns the value of the last occurrence of flag in args, as
// --flag ("") or --flag=value, and whether it occurs at all.
func flagValue(args []string, flag string) (string, bool) {
	val, found := "", false
	for _, a := range args {
		switch {
		case a == flag:
			val, found = "", true
		case strings.HasPrefix(a, flag+"="):
			val, found = strings.TrimPrefix(a, flag+"="), true
		}
	}
	return val, found
}

// flagOn reports whether args turn the boolean flag on. Values parse the way
// the Go flag and pflag libraries do (1, t, true, TRUE, 0, f, false, ...),
// and the last occurrence wins. A value that does not parse yields
// unparsed, so each caller picks the side that keeps the command steered.
func flagOn(args []string, flag string, unparsed bool) bool {
	on := false
	for _, a := range args {
		switch {
		case a == flag:
			on = true
		case strings.HasPrefix(a, flag+"="):
			v, err := strconv.ParseBool(strings.TrimPrefix(a, flag+"="))
			if err != nil {
				v = unparsed
			}
			on = v
		}
	}
	return on
}

// wrapper describes a command that runs another command given as its
// remaining arguments, such as sudo or env.
type wrapper struct {
	argOpts     map[string]bool // options that take the next word as a value
	assignments bool            // NAME=value words may appear before the command
	lookupOpts  map[string]bool // options that only look the command up (command -v)
	splitOpts   map[string]bool // options whose value is itself a command line (env -S)
	positional  int             // plain arguments before the command (timeout's duration)
	shellString bool            // a single remaining word is a shell command line (watch)
	appendsArgs bool            // the wrapper adds arguments the hook cannot see (xargs)
}

func set(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, it := range items {
		m[it] = true
	}
	return m
}

var timeoutWrapper = wrapper{argOpts: set("-s", "--signal", "-k", "--kill-after"), positional: 1}

var wrappers = map[string]wrapper{
	"env": {argOpts: set("-u", "--unset", "-C", "--chdir"), assignments: true, splitOpts: set("-S", "--split-string")},
	"sudo": {argOpts: set("-u", "--user", "-g", "--group", "-h", "--host", "-C", "--close-from", "-D", "--chdir",
		"-p", "--prompt", "-r", "--role", "-t", "--type", "-U", "--other-user", "-T", "--command-timeout"), assignments: true},
	"doas":       {argOpts: set("-u", "-C")},
	"command":    {lookupOpts: set("-v", "-V")},
	"builtin":    {},
	"exec":       {argOpts: set("-a")},
	"nohup":      {},
	"time":       {argOpts: set("-f", "--format", "-o", "--output")},
	"nice":       {argOpts: set("-n", "--adjustment")},
	"timeout":    timeoutWrapper,
	"gtimeout":   timeoutWrapper,
	"stdbuf":     {argOpts: set("-i", "-o", "-e", "--input", "--output", "--error")},
	"unbuffer":   {},
	"caffeinate": {argOpts: set("-t", "-w")},
	"ionice":     {argOpts: set("-c", "-n", "-p", "--class", "--classdata")},
	"watch":      {argOpts: set("-n", "--interval", "-q", "--equexit"), shellString: true},
	"xargs": {argOpts: set("-I", "-L", "-n", "-P", "-s", "-d", "-E", "-a", "--max-args", "--max-procs",
		"--max-chars", "--delimiter", "--eof", "--arg-file", "--max-lines", "--process-slot-var"), appendsArgs: true},
}

var shells = set("sh", "bash", "zsh", "dash", "ksh", "mksh", "ash", "fish")

// reservedWords may precede a command without being one.
var reservedWords = set("!", "{", "}", "if", "then", "else", "elif", "do", "while", "until", "coproc")

// Inspect returns the first steered command in a shell command line, or nil
// when the line runs none.
func Inspect(script string) *Finding {
	return inspect(script, 0)
}

func inspect(script string, depth int) *Finding {
	if depth > maxDepth {
		return nil
	}
	toks, subs := lex(script)
	for _, s := range subs {
		if f := inspect(s, depth+1); f != nil {
			return f
		}
	}
	for _, c := range commands(toks) {
		if f := inspectCommand(c, c.words, depth); f != nil {
			return f
		}
	}
	return nil
}

func isAssignment(w string) bool {
	eq := strings.IndexByte(w, '=')
	if eq <= 0 {
		return false
	}
	name := strings.TrimSuffix(w[:eq], "+")
	for i, r := range name {
		ok := r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9')
		if !ok {
			return false
		}
	}
	return name != ""
}

// commandName normalises a command word to the name it would run:
// /usr/local/bin/aws, ./aws and AWS.exe are all aws, and a package runner's
// aws-cdk@2.150.0 is aws-cdk.
func commandName(w string) string {
	n := strings.ToLower(path.Base(strings.ReplaceAll(w, `\`, "/")))
	if at := strings.LastIndexByte(n, '@'); at > 0 {
		n = n[:at]
	}
	return strings.TrimSuffix(n, ".exe")
}

func inspectCommand(c *simpleCommand, words []string, depth int) *Finding {
	if depth > maxDepth {
		return nil
	}
	words = stripLeading(words)
	if len(words) == 0 {
		return nil
	}
	name := commandName(words[0])
	args := words[1:]

	if forms, ok := tools[name]; ok {
		if isLocal(forms, args) {
			return nil
		}
		return &Finding{Tool: canonicalTool(name), Command: strings.Join(words, " ")}
	}
	if w, ok := wrappers[name]; ok {
		return inspectWrapped(c, w, args, depth)
	}
	if shells[name] {
		return inspectShell(c, args, depth)
	}
	switch name {
	case "eval":
		return inspect(strings.Join(args, " "), depth+1)
	case "npx", "bunx":
		return inspectRunner(c, args, depth)
	case "npm":
		if len(args) > 0 && (args[0] == "exec" || args[0] == "x") {
			return inspectRunner(c, args[1:], depth)
		}
	case "pnpm", "yarn":
		if len(args) > 0 && (args[0] == "dlx" || args[0] == "exec" || args[0] == "run") {
			return inspectRunner(c, args[1:], depth)
		}
		// yarn and pnpm run a package binary named as their first argument.
		if len(args) > 0 {
			if _, ok := tools[commandName(args[0])]; ok {
				return inspectCommand(c, args, depth+1)
			}
		}
	}
	return nil
}

// stripLeading drops the reserved words and NAME=value assignments that
// may precede a command. For "function NAME { body; }" it drops the
// keyword and the name; the body follows in the same simple command
// (after {) or in the next one (after NAME()). select and for need no
// entry: their own words are not a command, and the loop body comes after
// do, which is reserved.
func stripLeading(words []string) []string {
	for len(words) > 0 {
		switch {
		case words[0] == "function":
			words = words[min(2, len(words)):]
		case reservedWords[words[0]] || isAssignment(words[0]):
			words = words[1:]
		default:
			return words
		}
	}
	return words
}

func canonicalTool(name string) string {
	if name == "aws-cdk" {
		return "cdk"
	}
	return name
}

// shortGroup reads a group of short options (-iu, -sKILL) the way getopt
// does: letters are flags until one takes a value, which is the rest of
// the group or, when that letter ends the group, the next word. It returns
// how many words the group consumes, the command line of a split option
// (env -S) with the words after it, and whether a lookup option (command
// -v) means nothing runs.
func (w wrapper) shortGroup(group string, after []string) (skip int, line string, lookup bool) {
	for j := 1; j < len(group); j++ {
		opt := "-" + group[j:j+1]
		inline := group[j+1:]
		switch {
		case w.lookupOpts[opt]:
			return 0, "", true
		case w.splitOpts[opt]:
			if inline != "" {
				return 0, strings.Join(append([]string{inline}, after...), " "), false
			}
			if len(after) > 0 {
				return 0, strings.Join(after, " "), false
			}
			return 1, "", false
		case w.argOpts[opt]:
			if inline != "" {
				return 1, "", false
			}
			return 2, "", false
		}
	}
	return 1, "", false
}

func inspectWrapped(c *simpleCommand, w wrapper, args []string, depth int) *Finding {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if w.assignments && isAssignment(a) {
			i++
			continue
		}
		if len(a) > 2 && a[0] == '-' && a[1] != '-' {
			// A short-option group such as sudo -iu ops or env -iS'...'.
			skip, line, lookup := w.shortGroup(a, args[i+1:])
			switch {
			case lookup:
				return nil
			case line != "":
				return inspect(line, depth+1)
			}
			i += skip
			continue
		}
		if name, val, ok := strings.Cut(a, "="); ok && strings.HasPrefix(name, "--") {
			// --split-string=LINE carries its command line inline; any other
			// --opt=value is one word, whether or not opt takes a value.
			if w.splitOpts[name] {
				return inspect(strings.Join(append([]string{val}, args[i+1:]...), " "), depth+1)
			}
			i++
			continue
		}
		if len(a) > 1 && a[0] == '-' {
			if w.lookupOpts[a] {
				return nil
			}
			if w.splitOpts[a] && i+1 < len(args) {
				line := strings.Join(append([]string{args[i+1]}, args[i+2:]...), " ")
				return inspect(line, depth+1)
			}
			if w.argOpts[a] {
				i += 2
				continue
			}
			i++
			continue
		}
		if a == "-" {
			i++
			continue
		}
		break
	}
	i += w.positional
	if i >= len(args) {
		return nil
	}
	rest := args[i:]
	if w.shellString && len(rest) == 1 {
		return inspect(rest[0], depth+1)
	}
	if w.appendsArgs {
		// xargs adds words from stdin, so a bare tool name here is not the
		// harmless usage-printing form: "xargs aws" runs aws with arguments.
		if inner := stripLeading(rest); len(inner) == 1 {
			if _, ok := tools[commandName(inner[0])]; ok {
				name := canonicalTool(commandName(inner[0]))
				return &Finding{Tool: name, Command: inner[0] + " (arguments from xargs)"}
			}
		}
	}
	return inspectCommand(c, rest, depth+1)
}

// inspectShell handles sh, bash and friends: -c runs its argument as a
// command line; -s, or no script argument, means the shell reads commands
// from stdin (a here-document, a here-string, or echo piped into it), with
// any remaining words as positional parameters.
func inspectShell(c *simpleCommand, args []string, depth int) *Finding {
	runsString, readsStdin := false, false
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" || a == "-" {
			i++
			break
		}
		if len(a) < 2 || (a[0] != '-' && a[0] != '+') {
			break
		}
		i++
		switch {
		case a == "--rcfile" || a == "--init-file":
			i++
		case a == "--command":
			runsString = true
		case strings.HasPrefix(a, "--"):
		default:
			// A short-option group such as -euo pipefail or -lc: every o
			// or O in it takes the next word as its argument.
			group := a[1:]
			i += strings.Count(group, "o") + strings.Count(group, "O")
			if strings.ContainsRune(group, 'c') {
				runsString = true
			}
			if a[0] == '-' && strings.ContainsRune(group, 's') {
				readsStdin = true
			}
		}
	}
	if runsString {
		if i < len(args) {
			return inspect(args[i], depth+1)
		}
		return nil
	}
	if i < len(args) && !readsStdin {
		// A script file: its contents are not visible to the hook.
		return nil
	}
	for _, text := range c.stdinText {
		if f := inspect(text, depth+1); f != nil {
			return f
		}
	}
	if p := c.pipedFrom; p != nil && len(p.words) > 1 {
		switch commandName(p.words[0]) {
		case "echo", "printf":
			return inspect(strings.Join(p.words[1:], " "), depth+1)
		}
	}
	return nil
}

// inspectRunner handles package runners (npx, bunx, npm exec, pnpm dlx,
// yarn dlx): options first, then the package binary and its arguments.
func inspectRunner(c *simpleCommand, args []string, depth int) *Finding {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if a == "-c" || a == "--call" {
			if i+1 < len(args) {
				return inspect(args[i+1], depth+1)
			}
			return nil
		}
		if len(a) > 1 && a[0] == '-' {
			if runnerArgOpts[a] {
				i += 2
				continue
			}
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return nil
	}
	return inspectCommand(c, args[i:], depth+1)
}

// runnerArgOpts are package-runner options that take the next word.
var runnerArgOpts = set("-p", "--package")
