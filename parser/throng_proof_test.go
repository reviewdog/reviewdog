package parser

import (
	"strings"
	"testing"
)

const passedThrongProof = `{
  "schema":"throng.verdict/1",
  "outcome":"verified_change",
  "exit_code":0,
  "evidence":"proof",
  "checks":{"ran":true,"passed":2,"failed":0},
  "gates":[{"name":"test","status":"pass"},{"name":"proof","status":"pass"}],
  "proof":{"kept":[{"name":"private-test","file":"private/path.py"}],"candidate_failures":[],"discarded":[]},
  "applied":true
}`

func TestThrongProofParser(t *testing.T) {
	failed := strings.NewReplacer(
		`"verified_change"`, `"not_verified"`,
		`"exit_code":0`, `"exit_code":3`,
		`"name":"proof","status":"pass"`, `"name":"proof","status":"fail"`,
		`"candidate_failures":[]`, `"candidate_failures":["private-test"]`,
	).Replace(passedThrongProof)
	withClaim := func(verdict, claim string) string {
		return strings.TrimSuffix(verdict, "}") + `,"claim_gate":` + claim + "}"
	}
	tests := []struct {
		name string
		data string
		want string
	}{
		{name: "raw verdict", data: passedThrongProof},
		{name: "CI summary", data: `{"status":"verified","exit_code":0,"verdict":` + passedThrongProof + `}`},
		{name: "headless stream", data: `{"type":"session.message","text":"private prompt"}` + "\n" + `{"type":"session.turn","phase":"end","outcome":{"text":"private output"},"verdict":` + passedThrongProof + `}` + "\n" + `{"type":"result","exit_code":0,"outcome":{"text":"private output"},"verdict":` + passedThrongProof + `}`},
		{name: "failed proof", data: failed, want: "independent proof failed (1 kept tests, 1 reported failures)"},
		{name: "no kept proof", data: strings.ReplaceAll(passedThrongProof, `"name":"proof","status":"pass"`, `"name":"proof","status":"none_kept"`), want: "did not establish independent proof"},
		{name: "no proof gate", data: strings.ReplaceAll(passedThrongProof, `,{"name":"proof","status":"pass"}`, ""), want: "did not establish independent proof"},
		{name: "tests only", data: strings.ReplaceAll(passedThrongProof, `"evidence":"proof"`, `"evidence":"existing_tests"`), want: "did not verify the change"},
		{name: "bad check", data: strings.ReplaceAll(passedThrongProof, `"failed":0`, `"failed":1`), want: "did not verify the change"},
		{name: "withheld claim", data: withClaim(strings.NewReplacer(`"verified_change"`, `"not_verified"`, `"exit_code":0`, `"exit_code":3`).Replace(passedThrongProof), `{"withheld":true,"disagreement":["private decision"]}`), want: "withheld the completion claim"},
		{name: "invalid verified claim", data: withClaim(passedThrongProof, `{"reach":false}`), want: "invalid or incomplete"},
		{name: "all kept tests discarded", data: withClaim(passedThrongProof, `{"discarded_on_sketch":["private-test"]}`), want: "invalid or incomplete"},
		{name: "malformed kept proof", data: strings.ReplaceAll(passedThrongProof, `{"name":"private-test","file":"private/path.py"}`, `null`), want: "invalid or incomplete"},
		{name: "missing failures", data: strings.ReplaceAll(passedThrongProof, `"candidate_failures":[],`, ""), want: "invalid or incomplete"},
		{name: "masked failed command", data: `{"type":"result","exit_code":0,"verdict":` + failed + `}`, want: "invalid or incomplete"},
		{name: "missing result", data: `{"type":"session.message","text":"private prompt"}`, want: "invalid or incomplete"},
		{name: "no final result after turn verdict", data: `{"type":"session.turn","phase":"end","verdict":` + passedThrongProof + `}`, want: "invalid or incomplete"},
		{name: "late event", data: passedThrongProof + "\n" + `{"type":"session.message"}`, want: "invalid or incomplete"},
		{name: "multiple results", data: passedThrongProof + "\n" + passedThrongProof, want: "invalid or incomplete"},
		{name: "malformed JSON", data: passedThrongProof + "\n{", want: "invalid or incomplete"},
		{name: "non-verifying answer", data: `{"schema":"throng.verdict/1","outcome":"answered","exit_code":0,"gates":[]}`, want: "did not establish independent proof"},
		{name: "execution error", data: `{"type":"result","exit_code":2,"verdict":{"schema":"throng.verdict/1","outcome":"error","exit_code":2}}`, want: "execution error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diagnostics, err := (&ThrongProofParser{}).Parse(strings.NewReader(tt.data))
			if len(diagnostics) != 0 {
				t.Fatal("proof gate created source diagnostics")
			}
			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v; want %q", err, tt.want)
			} else if strings.Contains(err.Error(), "private-") || strings.Contains(err.Error(), "private/") || strings.Contains(err.Error(), "private decision") {
				t.Fatal("proof errors exposed private report data")
			}
		})
	}
}

func TestThrongProofParserStreams(t *testing.T) {
	p := &ThrongProofParser{}
	diagnostics, err := p.ParseStreams(strings.NewReader(passedThrongProof), strings.NewReader("private stderr logs"))
	if len(diagnostics) != 0 || err != nil {
		t.Fatalf("stdout proof with stderr progress should pass: %v %v", diagnostics, err)
	}
	if _, err := p.ParseStreams(strings.NewReader(""), strings.NewReader(passedThrongProof)); err == nil {
		t.Fatal("stderr cannot supply a missing verification verdict")
	}
}
