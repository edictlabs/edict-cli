package hook

import (
	"reflect"
	"testing"
)

// words returns the word tokens of src, in order.
func words(src string) []string {
	toks, _ := lex(src)
	var out []string
	for _, t := range toks {
		if t.kind == tokenWord {
			out = append(out, t.val)
		}
	}
	return out
}

func TestLexQuoting(t *testing.T) {
	cases := []struct {
		src  string
		want []string
	}{
		{`echo 'a b' "c d"`, []string{"echo", "a b", "c d"}},
		{`echo "a \"b\" \$c \\ \x"`, []string{"echo", `a "b" $c \ \x`}},
		{`echo $'a\tb\'c'`, []string{"echo", "a\tb'c"}},
		{`echo a\ b`, []string{"echo", "a b"}},
		{`echo ''`, []string{"echo", ""}},
		{"echo a 2>&1", []string{"echo", "a", "1"}},
	}
	for _, tc := range cases {
		if got := words(tc.src); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("words(%q) = %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestLexSubstitutions(t *testing.T) {
	cases := []struct {
		src  string
		want []string
	}{
		{`echo "$(printf '%s' "a b")"`, []string{`printf '%s' "a b"`}},
		{"echo `aws s3 ls`", []string{"aws s3 ls"}},
		{`diff <(echo a) >(cat)`, []string{"echo a", "cat"}},
		{`echo $(echo $(aws s3 ls))`, []string{"echo $(aws s3 ls)"}},
	}
	for _, tc := range cases {
		_, subs := lex(tc.src)
		if !reflect.DeepEqual(subs, tc.want) {
			t.Errorf("lex(%q) subs = %q, want %q", tc.src, subs, tc.want)
		}
	}
}

func TestLexHeredocs(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantBody string
		wantSubs []string
	}{
		{"plain", "cat <<EOF\nhello\nEOF\n", "hello\n", nil},
		{"tab stripped", "cat <<-EOF\n\thello\n\tEOF\n", "\thello\n", nil},
		{"quoted delimiter keeps substitutions literal", "cat <<'EOF'\n$(aws s3 ls)\nEOF\n", "$(aws s3 ls)\n", nil},
		{"unquoted delimiter expands substitutions", "cat <<EOF\n$(aws s3 ls)\nEOF\n", "$(aws s3 ls)\n", []string{"aws s3 ls"}},
		{"digit delimiter before redirect", "cat <<1>x\nhi\n1\n", "hi\n", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			toks, subs := lex(tc.src)
			body, found := "", false
			for _, tok := range toks {
				if tok.kind == tokenOp && (tok.val == "<<" || tok.val == "<<-") {
					body, found = tok.body, true
				}
			}
			if !found || body != tc.wantBody {
				t.Fatalf("body = %q (found %v), want %q", body, found, tc.wantBody)
			}
			if !reflect.DeepEqual(subs, tc.wantSubs) {
				t.Fatalf("subs = %q, want %q", subs, tc.wantSubs)
			}
		})
	}
}

func TestCommandsSplitAndStdin(t *testing.T) {
	toks, _ := lex("cd infra && echo 'terraform apply' | sh; bash <<< 'aws s3 ls'")
	cmds := commands(toks)
	var got [][]string
	for _, c := range cmds {
		got = append(got, c.words)
	}
	want := [][]string{{"cd", "infra"}, {"echo", "terraform apply"}, {"sh"}, {"bash"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	if p := cmds[2].pipedFrom; p == nil || !reflect.DeepEqual(p.words, want[1]) {
		t.Fatalf("sh pipedFrom = %+v, want the echo command", p)
	}
	if !reflect.DeepEqual(cmds[3].stdinText, []string{"aws s3 ls"}) {
		t.Fatalf("bash stdinText = %q, want the here-string", cmds[3].stdinText)
	}
}
