package hook

import (
	"fmt"
	"strings"
	"testing"
)

// steeredInvocations is one mutating invocation per steered tool.
var steeredInvocations = map[string]string{
	"aws":        "aws s3 rm s3://example-bucket/key",
	"aws-vault":  "aws-vault exec dev -- make deploy",
	"terraform":  "terraform apply -auto-approve",
	"tofu":       "tofu destroy",
	"terragrunt": "terragrunt run-all apply",
	"kubectl":    "kubectl delete deployment web",
	"helm":       "helm upgrade --install web ./chart",
	"pulumi":     "pulumi up --yes",
	"cdk":        "cdk deploy MyStack",
	"gcloud":     "gcloud compute instances delete vm-1",
	"az":         "az group delete --name rg-1",
	"eksctl":     "eksctl delete cluster --name c1",
}

func TestEveryToolSteeredInEveryForm(t *testing.T) {
	forms := []struct {
		name string
		wrap func(cmd string) string
	}{
		{"plain", func(c string) string { return c }},
		{"absolute path", func(c string) string { return "/usr/local/bin/" + c }},
		{"relative path", func(c string) string { return "./node_modules/.bin/" + c }},
		{"env prefix", func(c string) string { return "env AWS_REGION=us-east-1 " + c }},
		{"env -i", func(c string) string { return "env -i PATH=/usr/bin " + c }},
		{"assignment prefix", func(c string) string { return "AWS_PROFILE=dev " + c }},
		{"sudo", func(c string) string { return "sudo " + c }},
		{"sudo -u", func(c string) string { return "sudo -u ops -E " + c }},
		{"sudo -iu group", func(c string) string { return "sudo -iu ops " + c }},
		{"sudo -uops inline", func(c string) string { return "sudo -Euops " + c }},
		{"env -iu group", func(c string) string { return "env -iu HOME " + c }},
		{"env -iS split", func(c string) string { return "env -iS '" + c + "'" }},
		{"sudo env", func(c string) string { return "sudo env FOO=1 " + c }},
		{"after &&", func(c string) string { return "cd infra && " + c }},
		{"after ||", func(c string) string { return "false || " + c }},
		{"after ;", func(c string) string { return "echo start; " + c }},
		{"after newline", func(c string) string { return "echo start\n" + c }},
		{"background &", func(c string) string { return c + " & wait" }},
		{"piped out", func(c string) string { return c + " | tee out.log" }},
		{"piped in", func(c string) string { return "yes | " + c }},
		{"pipe stderr |&", func(c string) string { return c + " |& cat" }},
		{"redirected", func(c string) string { return c + " > out.log 2>&1" }},
		{"subshell", func(c string) string { return "(cd infra && " + c + ")" }},
		{"brace group", func(c string) string { return "{ " + c + "; }" }},
		{"bash -c double", func(c string) string { return `bash -c "` + c + `"` }},
		{"sh -c single", func(c string) string { return "sh -c '" + c + "'" }},
		{"bash -lc", func(c string) string { return "bash -lc '" + c + "'" }},
		{"bash -e -o pipefail -c", func(c string) string { return "bash -e -o pipefail -c '" + c + "'" }},
		{"bash -euo pipefail -c", func(c string) string { return "bash -euo pipefail -c '" + c + "'" }},
		{"bash -s with arguments", func(c string) string { return "echo '" + c + "' | bash -s -- prod" }},
		{"heredoc to bash -s", func(c string) string { return "bash -s prod <<'EOF'\n" + c + "\nEOF" }},
		{"zsh -c absolute", func(c string) string { return "/bin/zsh -c '" + c + "'" }},
		{"nested shells", func(c string) string { return `bash -c "sh -c '` + c + `'"` }},
		{"command substitution", func(c string) string { return "echo $(" + c + ")" }},
		{"quoted substitution", func(c string) string { return `echo "result: $(` + c + `)"` }},
		{"backticks", func(c string) string { return "echo `" + c + "`" }},
		{"process substitution", func(c string) string { return "diff <(" + c + ") expected.txt" }},
		{"eval", func(c string) string { return "eval '" + c + "'" }},
		{"timeout", func(c string) string { return "timeout -s KILL 300 " + c }},
		{"nohup", func(c string) string { return "nohup " + c }},
		{"time", func(c string) string { return "time " + c }},
		{"exec", func(c string) string { return "exec " + c }},
		{"command", func(c string) string { return "command " + c }},
		{"xargs", func(c string) string { return "echo x | xargs -I {} " + c }},
		{"watch string", func(c string) string { return "watch -n 5 '" + c + "'" }},
		{"heredoc to bash", func(c string) string { return "bash <<'EOF'\necho hi\n" + c + "\nEOF" }},
		{"here-string to sh", func(c string) string { return "sh <<< '" + c + "'" }},
		{"echo piped to sh", func(c string) string { return "echo '" + c + "' | sh" }},
		{"if block", func(c string) string { return "if true; then " + c + "; fi" }},
		{"for loop", func(c string) string { return "for i in 1 2; do " + c + "; done" }},
		{"escaped name", func(c string) string { return `\` + c }},
		{"quoted name", func(c string) string { return `"` + strings.Replace(c, " ", `" `, 1) }},
		{"line continuation", func(c string) string { return strings.Replace(c, " ", " \\\n  ", 1) }},
	}
	for tool, inv := range steeredInvocations {
		for _, form := range forms {
			cmd := form.wrap(inv)
			t.Run(fmt.Sprintf("%s/%s", tool, form.name), func(t *testing.T) {
				f := Inspect(cmd)
				if f == nil {
					t.Fatalf("Inspect(%q) = nil, want %s steered", cmd, tool)
				}
				if f.Tool != tool {
					t.Fatalf("Inspect(%q).Tool = %q, want %q", cmd, f.Tool, tool)
				}
			})
		}
	}
}

func TestSteeredSpecificForms(t *testing.T) {
	cases := []struct {
		cmd  string
		tool string
	}{
		{"npx cdk deploy", "cdk"},
		{"npx --yes aws-cdk@2.150.0 deploy --all", "cdk"},
		{"npx -p aws-cdk cdk deploy", "cdk"},
		{"bunx cdk deploy", "cdk"},
		{"npm exec -- cdk deploy", "cdk"},
		{"pnpm dlx cdk deploy", "cdk"},
		{"pnpm exec cdk destroy", "cdk"},
		{"yarn cdk deploy", "cdk"},
		{"npx -c 'cdk deploy'", "cdk"},
		{"cdk synth", "cdk"},
		{"cdk diff", "cdk"},
		// Read-only commands are steered too: the agent needs no local creds.
		{"aws sts get-caller-identity", "aws"},
		{"aws s3 ls", "aws"},
		{"aws --profile help s3 ls", "aws"},
		{"terraform plan", "terraform"},
		{"terraform init", "terraform"},
		{"terraform -chdir=infra fmt", "terraform"},
		{"terraform state list", "terraform"},
		{"kubectl get pods", "kubectl"},
		{"kubectl version", "kubectl"},
		{"helm template web ./chart --validate", "helm"},
		{"helm template web ./chart --validate=1", "helm"},
		{"helm template web ./chart --dry-run=server", "helm"},
		{"helm template web ./chart --dry-run=SERVER", "helm"},
		{"helm template web ./chart --dry-run --dry-run=server", "helm"},
		{"env --split-string='aws s3 ls'", "aws"},
		{"env --split-string='terraform apply' -auto-approve", "terraform"},
		{"sudo --user=ops kubectl delete ns prod", "kubectl"},
		{"helm template web ./chart --validate=TRUE", "helm"},
		{"helm template web ./chart --validate=maybe", "helm"},
		{"helm template web ./chart --validate=false --validate", "helm"},
		{"kubectl version --client=false", "kubectl"},
		{"kubectl version --client=maybe", "kubectl"},
		{"helm list", "helm"},
		{"gcloud config list", "gcloud"},
		{"AWS --version s3 ls", "aws"},
		{"aws.exe s3 ls", "aws"},
		{"aws s3 ls # just listing", "aws"},
		{"cat <<EOF\n$(aws s3 ls)\nEOF", "aws"},
		{"cat <<1>x\nhi\n1\naws s3 ls", "aws"},
		{"env -S 'aws s3 ls'", "aws"},
		{"aws s3 rm \"s3://unterminated", "aws"},
		{"echo $(aws s3 ls", "aws"},
		{"f() { terraform apply; }; f", "terraform"},
		{"case $x in prod) terraform apply;; esac", "terraform"},
		{"function deploy { terraform apply; }", "terraform"},
		{"function deploy() { terraform apply; }; deploy", "terraform"},
		{"select env in dev prod; do helm upgrade web ./chart; done", "helm"},
		{"echo 's3 rm s3://b' | xargs aws", "aws"},
		{"xargs -n 1 /usr/local/bin/kubectl < cmds.txt", "kubectl"},
		{"find . -name '*.yaml' | xargs -0 AWS_PROFILE=x tofu", "tofu"},
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			f := Inspect(tc.cmd)
			if f == nil {
				t.Fatalf("Inspect(%q) = nil, want %s steered", tc.cmd, tc.tool)
			}
			if f.Tool != tc.tool {
				t.Fatalf("Inspect(%q).Tool = %q, want %q", tc.cmd, f.Tool, tc.tool)
			}
		})
	}
}

func TestAllowed(t *testing.T) {
	cases := []string{
		// Harmless mentions of a tool name.
		"grep -rn aws internal/",
		"grep terraform README.md | wc -l",
		"echo terraform",
		"echo 'aws s3 rm s3://b'",
		`printf "%s\n" kubectl`,
		"cat internal/aws/handler.go",
		"ls ~/.aws",
		"ls ./aws/",
		"go test ./internal/aws/... -run TestTerraform",
		`git commit -m "terraform apply is steered now"`,
		"git log --grep=kubectl",
		"which aws",
		"command -v terraform",
		"type kubectl",
		"man aws",
		"rg 'helm upgrade' docs/",
		"vim terraform/main.tf",
		"cat <<'EOF' > notes.md\naws s3 rm s3://b\nterraform apply\nEOF",
		"cat <<EOF > notes.md\naws s3 rm s3://b\nEOF",
		"echo aws | sh-check",
		"awscli-local-docs",
		"terraformer --help",
		"./scripts/aws-report.sh",
		"python3 -c 'print(\"aws\")'",
		"bash ./deploy.sh",
		"npm run build",
		"npx prettier --write .",
		"yarn install",
		"export AWS_REGION=us-east-1",
		"# aws s3 rm s3://b",
		"",
		"   ",
		// Local-only forms of steered tools.
		"aws --version",
		"aws help",
		"terraform version",
		"terraform -version",
		"terraform fmt -recursive",
		"terraform fmt -check modules/",
		"terraform validate",
		"tofu fmt",
		"kubectl version --client",
		"kubectl version --client=true",
		"kubectl version --client=1",
		"helm template web ./chart --validate=false",
		"helm template web ./chart --dry-run",
		"helm template web ./chart --dry-run=client",
		"helm template web ./chart --dry-run=none",
		"helm template web ./chart --dry-run=server --dry-run=client",
		"helm template web ./chart --validate --validate=0",
		"helm lint ./chart",
		"helm template web ./chart",
		"helm version",
		"pulumi version",
		"cdk --version",
		"gcloud version",
		"az --version",
		"eksctl version",
		"terraform",
		"cd infra && terraform fmt && terraform validate",
		"function aws_report { echo aws; }",
		"select x in aws gcp; do echo $x; done",
		"ls | xargs grep -l terraform",
	}
	for _, cmd := range cases {
		t.Run(cmd, func(t *testing.T) {
			if f := Inspect(cmd); f != nil {
				t.Fatalf("Inspect(%q) steered %s (%q), want allowed", cmd, f.Tool, f.Command)
			}
		})
	}
}

func TestDeepNestingTerminates(t *testing.T) {
	// Beyond maxDepth the hook stops following substitutions; it must
	// return rather than hang or overflow the stack, and still see the
	// command at the top level.
	deep := strings.Repeat("$(", 10000) + "true" + strings.Repeat(")", 10000)
	if f := Inspect("aws s3 ls " + deep); f == nil || f.Tool != "aws" {
		t.Fatalf("deeply nested line: got %+v, want aws steered", f)
	}

	shallow := strings.Repeat("$(echo ", 3) + "$(aws s3 ls)" + strings.Repeat(")", 3)
	if Inspect(shallow) == nil {
		t.Fatalf("Inspect(%q) = nil, want aws steered", shallow)
	}
}

func TestFindingCommandIsTheSimpleCommand(t *testing.T) {
	f := Inspect("cd infra && sudo terraform apply -auto-approve | tee log")
	if f == nil {
		t.Fatal("want terraform steered")
	}
	if f.Command != "terraform apply -auto-approve" {
		t.Fatalf("Command = %q, want %q", f.Command, "terraform apply -auto-approve")
	}
}

func TestSteeredToolsSortedAndComplete(t *testing.T) {
	got := SteeredTools()
	want := []string{"aws", "aws-vault", "az", "cdk", "eksctl", "gcloud", "helm", "kubectl", "pulumi", "terraform", "terragrunt", "tofu"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("SteeredTools() = %v, want %v", got, want)
	}
	for _, tool := range want {
		if _, ok := steeredInvocations[tool]; !ok {
			t.Errorf("tool %s has no steered invocation in the form test", tool)
		}
	}
}
