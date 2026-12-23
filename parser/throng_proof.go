package parser

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/reviewdog/reviewdog/proto/rdf"
)

const (
	throngVerdictSchema = "throng.verdict/1"
	throngSetupURL      = "https://throng.tensorust.com/start?source=integration"
	throngRecoveryURL   = "https://throng.tensorust.com/account?source=integration&intent=recovery&plan=pro&interval=month"
)

var _ StreamParser = &ThrongProofParser{}

// ThrongProofParser consumes the independent verification verdict emitted by
// Throng 0.6. Proof is a repository-wide gate, so it never invents a source line.
type ThrongProofParser struct{}

type throngGate struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type throngProof struct {
	Kept []struct {
		Name string `json:"name"`
		File string `json:"file"`
	} `json:"kept"`
	CandidateFailures []string `json:"candidate_failures"`
}

type throngClaimGate struct {
	Withheld          bool     `json:"withheld"`
	Empty             bool     `json:"empty"`
	Reach             *bool    `json:"reach"`
	Disagreement      []string `json:"disagreement"`
	DiscardedOnSketch []string `json:"discarded_on_sketch"`
}

type throngVerdict struct {
	Schema   string       `json:"schema"`
	Outcome  string       `json:"outcome"`
	ExitCode *int         `json:"exit_code"`
	Evidence string       `json:"evidence"`
	Gates    []throngGate `json:"gates"`
	Checks   *struct {
		Ran    bool    `json:"ran"`
		Failed *uint64 `json:"failed"`
	} `json:"checks"`
	Proof     *throngProof     `json:"proof"`
	ClaimGate *throngClaimGate `json:"claim_gate"`
}

type throngRecord struct {
	Type     string          `json:"type"`
	Schema   string          `json:"schema"`
	ExitCode *int            `json:"exit_code"`
	Verdict  json.RawMessage `json:"verdict"`
}

// Parse accepts the final JSON verdict on its own, the CI summary object, or
// the complete headless JSON stream. A missing or ambiguous result is an error.
func (p *ThrongProofParser) Parse(r io.Reader) ([]*rdf.Diagnostic, error) {
	const maxReportSize = 32 * 1024 * 1024
	limited := &io.LimitedReader{R: decodeBOM(r), N: maxReportSize + 1}
	decoder := json.NewDecoder(limited)
	var verdict *throngVerdict
	var sawEvent bool
	for {
		var raw json.RawMessage
		err := decoder.Decode(&raw)
		if limited.N == 0 {
			return nil, errors.New("throng verification report exceeds 32 MiB")
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || verdict != nil {
			return nil, invalidThrongVerdict()
		}
		var record throngRecord
		if err := json.Unmarshal(raw, &record); err != nil {
			return nil, invalidThrongVerdict()
		}
		switch {
		case record.Type == "result":
			if record.Schema != "" || json.Unmarshal(record.Verdict, &verdict) != nil || verdict == nil || !matchingThrongExit(record.ExitCode, verdict.ExitCode) {
				return nil, invalidThrongVerdict()
			}
		case strings.HasPrefix(record.Type, "session."):
			// session.turn end events also carry a verdict. Only the final
			// result line establishes the command's outcome and exit code.
			if record.Schema != "" {
				return nil, invalidThrongVerdict()
			}
			sawEvent = true
		case record.Type == "" && record.Verdict != nil:
			if sawEvent || record.Schema != "" || json.Unmarshal(record.Verdict, &verdict) != nil || verdict == nil || !matchingThrongExit(record.ExitCode, verdict.ExitCode) {
				return nil, invalidThrongVerdict()
			}
		case record.Type == "" && record.Schema == throngVerdictSchema && !sawEvent:
			if json.Unmarshal(raw, &verdict) != nil || verdict == nil {
				return nil, invalidThrongVerdict()
			}
		default:
			return nil, invalidThrongVerdict()
		}
	}
	if verdict == nil {
		return nil, invalidThrongVerdict()
	}
	return nil, checkThrongProof(verdict)
}

// ParseStreams reads stdout only. The Throng CLI writes progress and failure
// details to stderr, which are not part of its machine-readable verdict.
func (p *ThrongProofParser) ParseStreams(readers ...io.Reader) ([]*rdf.Diagnostic, error) {
	if len(readers) == 0 {
		return nil, invalidThrongVerdict()
	}
	return p.Parse(readers[0])
}

func invalidThrongVerdict() error {
	return errors.New("invalid or incomplete Throng 0.6 verification verdict")
}

func matchingThrongExit(outer, inner *int) bool {
	return outer != nil && inner != nil && *outer == *inner
}

func checkThrongProof(v *throngVerdict) error {
	if v.Schema != throngVerdictSchema || v.ExitCode == nil {
		return invalidThrongVerdict()
	}
	var expected int
	switch v.Outcome {
	case "verified_change", "answered":
		expected = 0
	case "not_verified", "unchecked_change", "no_change":
		expected = 3
	case "error":
		if *v.ExitCode != 1 && *v.ExitCode != 2 {
			return invalidThrongVerdict()
		}
		return errors.New("throng stopped with an execution error; inspect the trusted run log")
	default:
		return invalidThrongVerdict()
	}
	if *v.ExitCode != expected {
		return invalidThrongVerdict()
	}

	var status string
	for _, gate := range v.Gates {
		if gate.Name != "proof" {
			continue
		}
		if status != "" || gate.Status == "" {
			return invalidThrongVerdict()
		}
		status = gate.Status
	}
	kept, failed := 0, 0
	if v.Proof != nil {
		if v.Proof.Kept == nil || v.Proof.CandidateFailures == nil {
			return invalidThrongVerdict()
		}
		kept, failed = len(v.Proof.Kept), len(v.Proof.CandidateFailures)
		for _, test := range v.Proof.Kept {
			if test.Name == "" || test.File == "" {
				return invalidThrongVerdict()
			}
		}
		for _, failure := range v.Proof.CandidateFailures {
			if failure == "" {
				return invalidThrongVerdict()
			}
		}
	}
	if v.ClaimGate != nil {
		dropped := len(v.ClaimGate.DiscardedOnSketch)
		if dropped > kept {
			return invalidThrongVerdict()
		}
		kept -= dropped
		if v.ClaimGate.Withheld {
			if v.Outcome != "not_verified" {
				return invalidThrongVerdict()
			}
			return fmt.Errorf("throng withheld the completion claim; inspect the independent proof. For eligible hosted runs, optional Cloud Pro recovery ($15/month): %s", throngRecoveryURL)
		}
		if v.Outcome == "verified_change" && (v.ClaimGate.Empty || (v.ClaimGate.Reach != nil && !*v.ClaimGate.Reach) || len(v.ClaimGate.Disagreement) > 0) {
			return invalidThrongVerdict()
		}
	}
	switch status {
	case "fail":
		if v.Proof == nil || v.Outcome == "verified_change" {
			return invalidThrongVerdict()
		}
		return fmt.Errorf("throng independent proof failed (%d kept tests, %d reported failures). Inspect the acceptance tests. For eligible hosted runs, optional Cloud Pro recovery ($15/month): %s", kept, failed, throngRecoveryURL)
	case "", "none_kept", "not_run":
		return fmt.Errorf("throng did not establish independent proof (outcome: %s); run verified mode on a supported Python or Rust project. Free setup: %s", v.Outcome, throngSetupURL)
	case "pass":
		if v.Proof == nil || kept == 0 || failed != 0 {
			return invalidThrongVerdict()
		}
	default:
		return invalidThrongVerdict()
	}
	if v.Outcome != "verified_change" || v.Evidence != "proof" || v.Checks == nil || !v.Checks.Ran || v.Checks.Failed == nil || *v.Checks.Failed != 0 {
		return fmt.Errorf("throng did not verify the change (outcome: %s); inspect the check and proof results", v.Outcome)
	}
	return nil
}
