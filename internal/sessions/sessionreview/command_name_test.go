package sessionreview

import "testing"

func TestCommandNameIsTheWorkACommandRan(t *testing.T) {
	cases := []struct {
		command string
		want    string
	}{
		{`cd ~/repos/site && go test -race -run 'TestA|TestB' ./internal/server/ 2>&1 | tail -20`, "go test ./internal/server"},
		{`go vet ./... && go test ./...`, "go vet ./..."},
		{`go test ./a ./b ./c ./d -count=1`, "go test (4 targets)"},
		{`timeout 600 ./scripts/test-postgres.sh go test -p 2 ./internal/server`, "go test ./internal/server"},
		{`/bin/bash -lc 'cd /home/dana/repos/game && ./scripts/check.sh --all > /tmp/log 2>&1; tail /tmp/log'`, "scripts/check.sh"},
		{`ssh -o BatchMode=yes tower 'cd repos/game && cargo test -p sim --test network -- --nocapture'`, "cargo test -p sim --test network"},
		{`./scripts/build-host-run.sh cargo build --locked -q -p client --profile web-release`, "cargo build -p client --profile web-release"},
		{`./scripts/on-build-host.sh --fetch target/site --quiet ./scripts/build-site.sh --all 2>&1`, "scripts/build-site.sh"},
		{`./scripts/on-build-host.sh --fetch target/demo bash -c 'mkdir -p out && cargo run -q -p content > out/demo'`, "cargo run -p content"},
		{`./scripts/build-site.sh --out target/site`, "scripts/build-site.sh"},
		{`FAST=1 ./deploy.sh > /tmp/deploy.log 2>&1 &`, "deploy.sh"},
		{`/home/dana/repos/site/deploy.sh --now`, "deploy.sh"},
		{`npx playwright test e2e/login.spec.ts --workers=1`, "playwright test login.spec.ts"},
		{`npm run build:web && ls`, "npm run build:web"},
		{`if ! npm test; then exit 1; fi`, "npm test"},
		// A file that is read, searched or written about is not run.
		{`sed -n 1,80p deploy.sh; grep -n test scripts/check.sh`, ""},
		{"cat > notes.md <<'END'\nrun ./deploy.sh and go test ./...\nEND\necho 'go test ./... next'", ""},
		{`git log --oneline # go test ./...`, ""},
		{`git commit -m "make go test ./... faster; ./deploy.sh waits"`, ""},
	}
	for _, testCase := range cases {
		kind := sortStep("Bash", testCase.command, "")
		if testCase.want != "" {
			kind = sortStep("Bash", testCase.want, "")
		}
		if got := commandName(testCase.command, kind); got != testCase.want {
			t.Errorf("commandName(%q, %s) = %q; want %q", testCase.command, kind, got, testCase.want)
		}
	}
}

// A step is sorted by its whole command, and its name is of that kind: the
// build before a deploy does not name the deploy.
func TestCommandNameMatchesTheStepsKind(t *testing.T) {
	const command = `go build ./... && ./deploy.sh`
	if got := commandName(command, StepBuild); got != "go build ./..." {
		t.Errorf("the build is named %q", got)
	}
	if got := commandName(command, StepDeploy); got != "deploy.sh" {
		t.Errorf("the deploy is named %q", got)
	}
	if got := commandName(command, StepWaiting); got != "" {
		t.Errorf("waiting is named %q; only tests, builds, deploys and renders have names", got)
	}
}
