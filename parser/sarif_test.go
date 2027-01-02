package parser

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"os"
	"path/filepath"

	"github.com/google/go-cmp/cmp"
	"github.com/haya14busa/go-sarif/sarif"
	"github.com/reviewdog/reviewdog/pathutil"
	"github.com/reviewdog/reviewdog/proto/rdf"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/testing/protocmp"
)

func TestExampleSarifParser(t *testing.T) {
	p := NewSarifParser()
	for i, fixture := range fixtures {
		diagnostics, err := p.Parse(strings.NewReader(fixture[0]))
		if err != nil {
			t.Fatalf("fixtures[%d]: %v", i, err)
		}
		if len(diagnostics) == 0 {
			t.Errorf("empty diagnostics")
		}
		// The parser returns OS-native paths; reviewdog normalizes them to
		// slash-separated paths afterwards, as the fixtures expect.
		pathutil.NormalizePathInResults(diagnostics, "", "")
		for _, d := range diagnostics {
			rdjson, err := protojson.MarshalOptions{Indent: "  "}.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			var actualJSON map[string]any
			var expectJSON map[string]any
			if err := json.Unmarshal(rdjson, &actualJSON); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(fixture[1]), &expectJSON); err != nil {
				t.Fatal(err)
			}
			expectJSON["originalOutput"] = actualJSON["originalOutput"]
			if diff := cmp.Diff(actualJSON, expectJSON); diff != "" {
				t.Errorf("fixtures[%d] (-got, +want):\n%s", i, diff)
			}
		}
	}
}

func TestSarifParser_Suppressions(t *testing.T) {
	// SARIF 2.1.0 §3.27.23 + §3.35: a result with an "accepted" suppression
	// (Status absent or explicitly "accepted") should be skipped. Status
	// "rejected" or "underReview" must still emit diagnostics.
	sarifWithSuppression := func(suppressionsJSON string) string {
		return `{
			"version": "2.1.0",
			"runs": [
				{
					"results": [
						{
							"level": "warning",
							"locations": [
								{
									"physicalLocation": {
										"artifactLocation": {"uri": "main.tf"},
										"region": {"startLine": 1}
									}
								}
							],
							"message": {"text": "msg"},
							"ruleId": "CKV_AWS_338"` + suppressionsJSON + `
						}
					],
					"tool": {"driver": {"name": "checkov"}}
				}
			]
		}`
	}

	cases := []struct {
		name      string
		input     string
		wantCount int
	}{
		{
			name:      "suppressed: kind inSource, status absent (defaults to accepted)",
			input:     sarifWithSuppression(`, "suppressions": [{"kind": "inSource", "justification": "rationale"}]`),
			wantCount: 0,
		},
		{
			name:      "suppressed: kind inSource, status accepted",
			input:     sarifWithSuppression(`, "suppressions": [{"kind": "inSource", "status": "accepted", "justification": "rationale"}]`),
			wantCount: 0,
		},
		{
			name:      "suppressed: kind external, status absent",
			input:     sarifWithSuppression(`, "suppressions": [{"kind": "external"}]`),
			wantCount: 0,
		},
		{
			name:      "not suppressed: status rejected",
			input:     sarifWithSuppression(`, "suppressions": [{"kind": "inSource", "status": "rejected"}]`),
			wantCount: 1,
		},
		{
			name:      "not suppressed: status underReview",
			input:     sarifWithSuppression(`, "suppressions": [{"kind": "inSource", "status": "underReview"}]`),
			wantCount: 1,
		},
		{
			name:      "not suppressed: empty suppressions array",
			input:     sarifWithSuppression(`, "suppressions": []`),
			wantCount: 1,
		},
		{
			name:      "not suppressed: suppressions field absent",
			input:     sarifWithSuppression(``),
			wantCount: 1,
		},
		{
			name:      "suppressed: at least one accepted suppression among mixed",
			input:     sarifWithSuppression(`, "suppressions": [{"kind": "inSource", "status": "rejected"}, {"kind": "inSource", "status": "accepted"}]`),
			wantCount: 0,
		},
	}

	p := NewSarifParser()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diagnostics, err := p.Parse(strings.NewReader(tc.input))
			if err != nil {
				t.Fatalf("Parse error: %v", err)
			}
			if got := len(diagnostics); got != tc.wantCount {
				t.Errorf("len(diagnostics) = %d, want %d", got, tc.wantCount)
			}
		})
	}
}

func TestSarifParser_ResultKind(t *testing.T) {
	// SARIF 2.1.0 §3.27.9: "pass" and "notApplicable" results record that a
	// rule passed or did not apply, so they must not become diagnostics.
	sarifWithKind := func(kindJSON string) string {
		return `{
			"version": "2.1.0",
			"runs": [
				{
					"results": [
						{` + kindJSON + `
							"locations": [
								{
									"physicalLocation": {
										"artifactLocation": {"uri": "main.go"},
										"region": {"startLine": 1}
									}
								}
							],
							"message": {"text": "msg"},
							"ruleId": "R1"
						}
					],
					"tool": {"driver": {"name": "fixture"}}
				}
			]
		}`
	}

	cases := []struct {
		name      string
		input     string
		wantCount int
	}{
		{name: "kind absent (defaults to fail)", input: sarifWithKind(``), wantCount: 1},
		{name: "kind fail", input: sarifWithKind(`"kind": "fail", "level": "error",`), wantCount: 1},
		{name: "kind pass", input: sarifWithKind(`"kind": "pass", "level": "none",`), wantCount: 0},
		{name: "kind notApplicable", input: sarifWithKind(`"kind": "notApplicable", "level": "none",`), wantCount: 0},
		{name: "kind review", input: sarifWithKind(`"kind": "review",`), wantCount: 1},
		{name: "kind open", input: sarifWithKind(`"kind": "open",`), wantCount: 1},
		{name: "kind informational", input: sarifWithKind(`"kind": "informational",`), wantCount: 1},
	}

	p := NewSarifParser()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diagnostics, err := p.Parse(strings.NewReader(tc.input))
			if err != nil {
				t.Fatalf("Parse error: %v", err)
			}
			if got := len(diagnostics); got != tc.wantCount {
				t.Errorf("len(diagnostics) = %d, want %d", got, tc.wantCount)
			}
		})
	}
}

func TestSarifParser_ExtensionRules(t *testing.T) {
	const (
		errorRule   = `{"id": "R1", "helpUri": "https://example.com/error", "defaultConfiguration": {"level": "error"}}`
		warningRule = `{"id": "R1", "helpUri": "https://example.com/warning", "defaultConfiguration": {"level": "warning"}}`
	)
	cases := []struct {
		name         string
		tool         string
		wantSeverity rdf.Severity
		wantURL      string
	}{
		{
			name:         "rule in an extension",
			tool:         `{"driver": {"name": "CodeQL"}, "extensions": [{"name": "empty"}, {"name": "pack", "rules": [` + warningRule + `]}]}`,
			wantSeverity: rdf.Severity_WARNING,
			wantURL:      "https://example.com/warning",
		},
		{
			name:         "driver rule takes precedence",
			tool:         `{"driver": {"name": "CodeQL", "rules": [` + errorRule + `]}, "extensions": [{"name": "pack", "rules": [` + warningRule + `]}]}`,
			wantSeverity: rdf.Severity_ERROR,
			wantURL:      "https://example.com/error",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := `{"version": "2.1.0", "runs": [{"tool": ` + tc.tool + `, "results": [{"ruleId": "R1", "message": {"text": "msg"}}]}]}`
			diagnostics, err := NewSarifParser().Parse(strings.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}
			if len(diagnostics) != 1 {
				t.Fatalf("len(diagnostics) = %d, want 1", len(diagnostics))
			}
			if got := diagnostics[0].GetSeverity(); got != tc.wantSeverity {
				t.Errorf("severity = %v, want %v", got, tc.wantSeverity)
			}
			if got := diagnostics[0].GetCode().GetUrl(); got != tc.wantURL {
				t.Errorf("code URL = %q, want %q", got, tc.wantURL)
			}
		})
	}
}

func TestSarifParser_ReplacementInsertedContent(t *testing.T) {
	// Regression test for https://github.com/reviewdog/reviewdog/issues/2808:
	// ruff can emit a replacement without the optional insertedContent field.
	for _, tc := range []struct {
		name            string
		insertedContent string
		wantSuggestion  bool
		wantText        string
	}{
		{name: "absent"},
		{name: "null", insertedContent: `, "insertedContent": null`},
		{name: "text absent", insertedContent: `, "insertedContent": {}`},
		{name: "empty text", insertedContent: `, "insertedContent": {"text": ""}`, wantSuggestion: true},
		{name: "nonempty text", insertedContent: `, "insertedContent": {"text": "import sys"}`, wantSuggestion: true, wantText: "import sys"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := `{
				"version": "2.1.0",
				"runs": [{
					"tool": {"driver": {"name": "ruff"}},
					"results": [{
						"ruleId": "F401",
						"level": "error",
						"message": {"text": "unused import"},
						"locations": [{"physicalLocation": {
							"artifactLocation": {"uri": "src/main.py"},
							"region": {"startLine": 1, "startColumn": 1, "endLine": 1, "endColumn": 10}
						}}],
						"fixes": [{"artifactChanges": [{
							"artifactLocation": {"uri": "src/main.py"},
							"replacements": [{
								"deletedRegion": {"startLine": 1, "startColumn": 1, "endLine": 1, "endColumn": 10}` + tc.insertedContent + `
							}]
						}]}]
					}]
				}]
			}`
			got, err := NewSarifParser().Parse(strings.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}
			rng := &rdf.Range{
				Start: &rdf.Position{Line: 1},
				End:   &rdf.Position{Line: 1, Column: 10},
			}
			want := &rdf.Diagnostic{
				Message:  "unused import",
				Location: &rdf.Location{Path: "src/main.py", Range: rng},
				Severity: rdf.Severity_ERROR,
				Source:   &rdf.Source{Name: "ruff"},
				Code:     &rdf.Code{Value: "F401"},
			}
			if tc.wantSuggestion {
				want.Suggestions = []*rdf.Suggestion{{Range: rng, Text: tc.wantText}}
			}
			if diff := cmp.Diff([]*rdf.Diagnostic{want}, got, protocmp.Transform(), protocmp.IgnoreFields(&rdf.Diagnostic{}, "original_output")); diff != "" {
				t.Errorf("Parse() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSarifParser_ArtifactLocationIndex(t *testing.T) {
	input := `{
		"version": "2.1.0",
		"runs": [{
			"tool": {"driver": {"name": "fixture"}},
			"artifacts": [{"location": {"uri": "src/index-fixture.go"}}],
			"results": [{
				"message": {"text": "fixture finding"},
				"locations": [{"physicalLocation": {
					"artifactLocation": {"index": 0},
					"region": {"startLine": 7}
				}}]
			}]
		}]
	}`

	diagnostics, err := NewSarifParser().Parse(strings.NewReader(input))
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if got, want := len(diagnostics), 1; got != want {
		t.Fatalf("len(diagnostics) = %d, want %d", got, want)
	}
	if got, want := diagnostics[0].GetLocation().GetPath(), "src/index-fixture.go"; got != want {
		t.Errorf("location path = %q, want %q", got, want)
	}
}

func TestSarifParser_ArtifactLocationIndexUnresolved(t *testing.T) {
	tests := []struct {
		name             string
		artifactLocation string
		artifacts        string
	}{
		{name: "not set (-1)", artifactLocation: `{"index": -1}`, artifacts: `[{"location": {"uri": "src/a.go"}}]`},
		{name: "out of range", artifactLocation: `{"index": 1}`, artifacts: `[{"location": {"uri": "src/a.go"}}]`},
		{name: "no artifacts", artifactLocation: `{"index": 0}`, artifacts: `[]`},
		{name: "artifact without location", artifactLocation: `{"index": 0}`, artifacts: `[{"length": 10}]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := `{
				"version": "2.1.0",
				"runs": [{
					"tool": {"driver": {"name": "fixture"}},
					"artifacts": ` + tt.artifacts + `,
					"results": [
						{
							"message": {"text": "unresolved"},
							"locations": [{"physicalLocation": {
								"artifactLocation": ` + tt.artifactLocation + `,
								"region": {"startLine": 7}
							}}]
						},
						{
							"message": {"text": "resolved"},
							"locations": [{"physicalLocation": {
								"artifactLocation": {"uri": "src/b.go"},
								"region": {"startLine": 3}
							}}]
						}
					]
				}]
			}`

			diagnostics, err := NewSarifParser().Parse(strings.NewReader(input))
			if err != nil {
				t.Fatalf("Parse error: %v", err)
			}
			if got, want := len(diagnostics), 2; got != want {
				t.Fatalf("len(diagnostics) = %d, want %d", got, want)
			}
			if got := diagnostics[0].GetLocation().GetPath(); got != "" {
				t.Errorf("unresolved location path = %q, want empty", got)
			}
			if got, want := diagnostics[1].GetLocation().GetPath(), "src/b.go"; got != want {
				t.Errorf("resolved location path = %q, want %q", got, want)
			}
		})
	}
}

// basedir returns the working directory as a slash-separated absolute path,
// so that it can be embedded in JSON strings and URIs as is.
// On Windows, C:\work becomes /C:/work.
func basedir() string {
	wd, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	wd = filepath.ToSlash(wd)
	if !strings.HasPrefix(wd, "/") {
		wd = "/" + wd
	}
	return wd
}

var fixtures = [][]string{{
	fmt.Sprintf(`{
	"$schema": "https://raw.githubusercontent.com/oasis-tcs/sarif-spec/master/Schemata/sarif-schema-2.1.0.json",
	"version": "2.1.0",
	"runs": [
		{
			"originalUriBaseIds": {
				"SRCROOT": {
					"uri": "file://%s"
				}
			},
			"results": [
				{
					"level": "warning",
					"locations": [
						{
							"physicalLocation": {
								"artifactLocation": {
									"uri": "src/MyClass.kt",
									"uriBaseId": "SRCROOT"
								},
								"region": {
									"startLine": 10,
									"startColumn": 5,
									"endLine": 12,
									"endColumn": 15
								}
							}
						}
					],
					"message": {
						"text": "result message"
					},
					"ruleId": "rule_id"
				}
			],
			"tool": {
				"driver": {
					"informationUri": "https://example.com",
					"name": "driver_name",
					"rules": [
						{
							"helpUri": "https://example.com",
							"id": "rule_id",
							"name": "My Rule",
							"shortDescription": {
								"text": "Rule description"
							}
						}
					]
				}
			}
		}
	]
}`, basedir()), `{
	"message": "result message",
	"location": {
		"path": "src/MyClass.kt",
		"range": {
			"start": {
				"line": 10,
				"column": 5
			},
			"end": {
				"line": 12,
				"column": 15
			}
		}
	},
	"severity": "WARNING",
	"source": {
		"name": "driver_name",
		"url": "https://example.com"
	},
	"code": {
		"value": "rule_id",
		"url": "https://example.com"
	}
}`},
	{`{
	"runs": [
		{
			"originalUriBaseIds": {
				"SRCROOT": {
					"description": {
						"text": "uri deleted root"
					}
				}
			},
			"results": [
				{
					"locations": [
						{
							"physicalLocation": {
								"artifactLocation": {
									"uri": "src/MyClass.kt",
									"uriBaseId": "SRCROOT"
								},
								"region": {
									"startLine": 10
								}
							}
						}
					],
					"message": {
						"text": "message"
					},
					"ruleId": "rule_id"
				}
			],
			"tool": {
				"driver": {
					"name": "driver_name",
					"rules": [
						{
							"id": "rule_id",
							"defaultConfiguration": {
								"level": "error"
							}
						}
					]
				}
			}
		}
	]
}`, `{
	"message": "message",
	"location": {
		"path": "src/MyClass.kt",
		"range": {
			"start": {
				"line": 10
			}
		}
	},
	"severity": "ERROR",
	"source": {
		"name": "driver_name"
	},
	"code": {
		"value": "rule_id"
	}
}`},
	{`{
	"runs": [
		{
			"results": [
				{
					"locations": [
						{
							"physicalLocation": {
								"artifactLocation": {
									"uri": "src/MyClass.kt"
								},
								"region": {
									"startLine": 10
								}
							}
						}
					],
					"fixes": [
						{
							"artifactChanges": [
								{
									"artifactLocation": {
										"uri": "src/MyClass.kt"
									},
									"replacements": [
										{
											"deletedRegion": {
												"startLine": 10,
												"startColumn": 1,
												"endColumn": 1
											},
											"insertedContent": {
												"text": "// "
											}
										}
									]
								}
							]
						}
					],
					"message": {
						"markdown": "message"
					},
					"ruleId": "rule_id"
				}
			],
			"tool": {
				"driver": {
					"name": "driver_name"
				}
			}
		}
	]
}`, `{
	"message": "message",
	"location": {
		"path": "src/MyClass.kt",
		"range": {
			"start": {
				"line": 10
			}
		}
	},
	"source": {
		"name": "driver_name"
	},
	"code": {
		"value": "rule_id"
	},
	"suggestions": [
		{
			"range": {
				"start": {
					"line": 10,
					"column": 1
				},
				"end": {
					"line": 10,
					"column": 1
				}
			},
			"text": "// "
		}
	]
}`},
	{fmt.Sprintf(`{
	"runs": [
	  {
		"originalUriBaseIds": {
			"ROOTPATH": {
			  "uri": "%s"
			}
		  },
		"tool": {
		  "driver": {
			"name": "Trivy",
			"informationUri": "https://github.com/aquasecurity/trivy",
			"fullName": "Trivy Vulnerability Scanner",
			"version": "0.15.0",
			"rules": [
			  {
				"id": "CVE-2018-14618/curl",
				"name": "OS Package Vulnerability (Alpine)",
				"shortDescription": {
				  "text": "CVE-2018-14618 Package: curl"
				},
				"fullDescription": {
				  "text": "curl: NTLM password overflow via integer overflow."
				},
				"defaultConfiguration": {
				  "level": "error"
				},
				"helpUri": "https://avd.aquasec.com/nvd/cve-2018-14618",
				"help": {
				  "text": "Vulnerability CVE-2018-14618\nSeverity: CRITICAL\n...",
				  "markdown": "**Vulnerability CVE-2018-14618**\n| Severity..."
				},
				"properties": {
				  "tags": [
					"vulnerability",
					"CRITICAL",
					"curl"
				  ],
				  "precision": "very-high"
				}
			  }
			]
		  }
		},
		"results": [
		  {
			"ruleId": "CVE-2018-14618/curl",
			"ruleIndex": 0,
			"level": "error",
			"message": {
			  "text": "curl before version 7.61.1 is..."
			},
			"locations": [{
			  "physicalLocation": {
				"artifactLocation": {
				  "uri": "knqyf263/vuln-image (alpine 3.7.1)",
				  "uriBaseId": "ROOTPATH"
				}
			  }
			}]
		  }]
	  }
	]
  }
`, basedir()), `{
	"message": "curl before version 7.61.1 is...",
	"location": {
		"path": "knqyf263/vuln-image (alpine 3.7.1)"
	},
	"severity": "ERROR",
	"source": {
		"name": "Trivy",
		"url": "https://github.com/aquasecurity/trivy"
	},
	"code": {
		"value": "CVE-2018-14618/curl",
		"url": "https://avd.aquasec.com/nvd/cve-2018-14618"
	}
}`},
	{fmt.Sprintf(`{
	"runs": [ {
		"originalUriBaseIds": {
			"ROOTPATH": {
			  "uri": "%s"
			}
		},
		"tool": {
			"driver": {
				"name": "driver_name"
			}
		},
		"results": [
			{
				"ruleId": "PY2335",
				"message": {
          "text": "Use of tainted variable 'expr' in the insecure function 'eval'."
        },
				"locations": [
					{
						"physicalLocation": {
							"artifactLocation": {
								"uri": "3-Beyond-basics/bad-eval.py"
							},
							"region": {
								"startLine": 4
							}
						}
					}
				],
				"relatedLocations": [
					{
						"message": {
							"text": "The tainted data entered the system here."
						},
						"physicalLocation": {
							"artifactLocation": {
								"uri": "3-Beyond-basics/bad-eval.py"
							},
							"region": {
								"startLine": 3
							}
						}
					}
				]
			}
			]
	  } ]
  }
`, basedir()), `{
	"message": "Use of tainted variable 'expr' in the insecure function 'eval'.",
	"location": {
		"path": "3-Beyond-basics/bad-eval.py",
    "range": {
      "start": {
        "line": 4
      }
    }
	},
	"source": {
		"name": "driver_name"
	},
	"code": {
		"value": "PY2335"
	},
  "relatedLocations": [
    {
      "message": "The tainted data entered the system here.",
			"location": {
				"path": "3-Beyond-basics/bad-eval.py",
				"range": {
					"start": {
						"line": 3
					}
				}
			}
    }
  ]
}`},
}

func TestSarifParser_FileURIBaseWithDriveLetter(t *testing.T) {
	tests := []struct {
		name    string
		baseURI string
		basedir string
		want    string
	}{
		{name: "drive letter", baseURI: "file:///C:/work/repo/", basedir: "C:/work/repo", want: "src/main.go"},
		{name: "lowercase drive letter", baseURI: "file:///c:/work/repo/", basedir: "c:/work/repo", want: "src/main.go"},
		{name: "posix absolute path", baseURI: "file:///home/user/repo/", basedir: "/home/user/repo", want: "src/main.go"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uri, baseID := "src/main.go", "SRCROOT"
			baseURIs := map[string]sarif.ArtifactLocation{"SRCROOT": {URI: &tt.baseURI}}
			loc := sarif.ArtifactLocation{URI: &uri, URIBaseID: &baseID}
			got, err := getPath(loc, baseURIs, nil, filepath.FromSlash(tt.basedir))
			if err != nil {
				t.Fatalf("getPath error: %v", err)
			}
			if want := filepath.FromSlash(tt.want); got != want {
				t.Errorf("getPath = %q, want %q", got, want)
			}
		})
	}
}

func TestSarifParser_ChainedURIBaseIDs(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	rootURI := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(root), "/") + "/"}).String()
	for _, tc := range []struct {
		name  string
		bases string
	}{
		{name: "two levels", bases: `"REPOROOT": {"uri": ` + fmt.Sprintf("%q", rootURI) + `}, "SRCROOT": {"uri": "packages/app/src/", "uriBaseId": "REPOROOT"}`},
		{name: "three levels", bases: `"REPOROOT": {"uri": ` + fmt.Sprintf("%q", rootURI) + `}, "PKGROOT": {"uri": "packages/app/", "uriBaseId": "REPOROOT"}, "SRCROOT": {"uri": "src/", "uriBaseId": "PKGROOT"}`},
		{name: "direct base", bases: `"SRCROOT": {"uri": ` + fmt.Sprintf("%q", rootURI+"packages/app/src/") + `}`},
	} {
		for _, caller := range []string{"primary", "related", "fix"} {
			t.Run(tc.name+"/"+caller, func(t *testing.T) {
				primary := `{"uri": "packages/app/src/widget.go"}`
				related := `{"uri": "packages/app/src/other.go"}`
				fix := primary
				switch caller {
				case "primary":
					primary = `{"uri": "widget.go", "uriBaseId": "SRCROOT"}`
				case "related":
					related = `{"uri": "other.go", "uriBaseId": "SRCROOT"}`
				case "fix":
					fix = `{"uri": "widget.go", "uriBaseId": "SRCROOT"}`
				}
				input := fmt.Sprintf(`{
					"version": "2.1.0",
					"runs": [{
						"tool": {"driver": {"name": "ordinary-go-style-lint"}},
						"originalUriBaseIds": {%s},
						"results": [{
							"message": {"text": "exported declaration Widget should have a comment"},
							"level": "warning",
							"locations": [{"physicalLocation": {
								"artifactLocation": %s,
								"region": {"startLine": 3}
							}}],
							"relatedLocations": [{"message": {"text": "ordinary style context"}, "physicalLocation": {
								"artifactLocation": %s,
								"region": {"startLine": 3}
							}}],
							"fixes": [{"artifactChanges": [{
								"artifactLocation": %s,
								"replacements": [{
									"deletedRegion": {"startLine": 3, "startColumn": 1, "endLine": 3, "endColumn": 1},
									"insertedContent": {"text": "// Widget is a style example.\n"}
								}]
							}]}]
						}]
					}]
				}`, tc.bases, primary, related, fix)
				got, err := NewSarifParser().Parse(strings.NewReader(input))
				if err != nil {
					t.Fatal(err)
				}
				for _, d := range got {
					wantPath := "packages/app/src/widget.go"
					if caller == "primary" {
						wantPath = filepath.FromSlash(wantPath)
					}
					if d.GetLocation().GetPath() != wantPath {
						t.Errorf("Parse() path = %q, want %q", d.GetLocation().GetPath(), wantPath)
					}
					d.Location.Path = filepath.ToSlash(d.Location.Path)
					for _, related := range d.RelatedLocations {
						related.Location.Path = filepath.ToSlash(related.Location.Path)
					}
				}
				rng := &rdf.Range{Start: &rdf.Position{Line: 3}}
				want := []*rdf.Diagnostic{{
					Message:  "exported declaration Widget should have a comment",
					Location: &rdf.Location{Path: "packages/app/src/widget.go", Range: rng},
					Severity: rdf.Severity_WARNING,
					Source:   &rdf.Source{Name: "ordinary-go-style-lint"},
					RelatedLocations: []*rdf.RelatedLocation{{
						Message:  "ordinary style context",
						Location: &rdf.Location{Path: "packages/app/src/other.go", Range: rng},
					}},
					Suggestions: []*rdf.Suggestion{{
						Range: &rdf.Range{Start: &rdf.Position{Line: 3, Column: 1}, End: &rdf.Position{Line: 3, Column: 1}},
						Text:  "// Widget is a style example.\n",
					}},
				}}
				if diff := cmp.Diff(want, got, protocmp.Transform(), protocmp.IgnoreFields(&rdf.Diagnostic{}, "original_output")); diff != "" {
					t.Errorf("Parse() mismatch (-want +got):\n%s", diff)
				}
			})
		}
	}
}

func TestSarifParser_ResolveURIBaseIDs(t *testing.T) {
	p := func(s string) *string { return &s }
	root := filepath.Join(t.TempDir(), "repo with space")
	rootURI := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(root), "/") + "/"}).String()
	tests := []struct {
		name    string
		loc     sarif.ArtifactLocation
		bases   map[string]sarif.ArtifactLocation
		want    string
		wantErr bool
	}{
		{
			name: "absolute base with parent",
			loc:  sarif.ArtifactLocation{URI: p("a.go"), URIBaseID: p("SRCROOT")},
			bases: map[string]sarif.ArtifactLocation{
				"SRCROOT":   {URI: p(rootURI), URIBaseID: p("ELSEWHERE")},
				"ELSEWHERE": {URI: p("file:///elsewhere/")},
			},
			want: "a.go",
		},
		{
			name: "absolute location with base",
			loc:  sarif.ArtifactLocation{URI: p(rootURI + "a.go"), URIBaseID: p("SRCROOT")},
			bases: map[string]sarif.ArtifactLocation{
				"SRCROOT": {URI: p("file:///elsewhere/")},
			},
			want: "a.go",
		},
		{
			name: "two levels",
			loc:  sarif.ArtifactLocation{URI: p("a.go"), URIBaseID: p("SRCROOT")},
			bases: map[string]sarif.ArtifactLocation{
				"SRCROOT":  {URI: p("src/"), URIBaseID: p("REPOROOT")},
				"REPOROOT": {URI: p(rootURI + "packages/app/")},
			},
			want: "packages/app/src/a.go",
		},
		{
			name: "three levels",
			loc:  sarif.ArtifactLocation{URI: p("a.go"), URIBaseID: p("SRCROOT")},
			bases: map[string]sarif.ArtifactLocation{
				"SRCROOT":  {URI: p("src/"), URIBaseID: p("PKGROOT")},
				"PKGROOT":  {URI: p("packages/app/"), URIBaseID: p("REPOROOT")},
				"REPOROOT": {URI: p(rootURI)},
			},
			want: "packages/app/src/a.go",
		},
		{
			name: "undefined parent",
			loc:  sarif.ArtifactLocation{URI: p("a.go"), URIBaseID: p("SRCROOT")},
			bases: map[string]sarif.ArtifactLocation{
				"SRCROOT": {URI: p("src/"), URIBaseID: p("REPOROOT")},
			},
			want: "src/a.go",
		},
		{
			name: "direct base",
			loc:  sarif.ArtifactLocation{URI: p("a.go"), URIBaseID: p("SRCROOT")},
			bases: map[string]sarif.ArtifactLocation{
				"SRCROOT": {URI: p(rootURI + "packages/app/src/")},
			},
			want: "packages/app/src/a.go",
		},
		{
			name: "unbased",
			loc:  sarif.ArtifactLocation{URI: p("src/a.go")},
			want: "src/a.go",
		},
		{
			name: "join error keeps relative path",
			loc:  sarif.ArtifactLocation{URI: p("src/a.go"), URIBaseID: p("SRCROOT")},
			bases: map[string]sarif.ArtifactLocation{
				"SRCROOT": {URI: p("%zz")},
			},
			want: "src/a.go",
		},
		{
			name: "unescaped relative path with base",
			loc:  sarif.ArtifactLocation{URI: p("100%.go"), URIBaseID: p("SRCROOT")},
			bases: map[string]sarif.ArtifactLocation{
				"SRCROOT": {URI: p(rootURI + "sub/")},
			},
			want: "sub/100%.go",
		},
		{
			name: "unescaped relative path with relative base",
			loc:  sarif.ArtifactLocation{URI: p("100%.go"), URIBaseID: p("SRCROOT")},
			bases: map[string]sarif.ArtifactLocation{
				"SRCROOT":  {URI: p("src/"), URIBaseID: p("REPOROOT")},
				"REPOROOT": {URI: p(rootURI + "sub/")},
			},
			want: "sub/src/100%.go",
		},
		{
			name: "invalid escape is kept as a plain path",
			loc:  sarif.ArtifactLocation{URI: p("%zz")},
			want: "%zz",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := getPath(tt.loc, tt.bases, nil, root)
			if (err != nil) != tt.wantErr {
				t.Fatalf("getPath error = %v, want error %v", err, tt.wantErr)
			}
			if want := tt.want; filepath.ToSlash(got) != want {
				t.Errorf("getPath = %q, want %q", got, want)
			}
		})
	}
}

func TestSarifParser_TestFileURI(t *testing.T) {
	for _, root := range []string{"/work/repo with space#", "C:/work/repo with space#"} {
		t.Run(root, func(t *testing.T) {
			path := "/" + strings.TrimPrefix(filepath.ToSlash(root), "/") + "/"
			uri := (&url.URL{Scheme: "file", Path: path}).String()
			got, err := url.Parse(uri)
			if err != nil {
				t.Fatal(err)
			}
			if got.Scheme != "file" || got.Host != "" || got.Path != path || got.Fragment != "" {
				t.Errorf("url.Parse(%q) = %#v, want file URI with path %q and empty host/fragment", uri, got, path)
			}
			if !strings.Contains(uri, "%20") || !strings.Contains(uri, "%23") {
				t.Errorf("file URI is not escaped: %q", uri)
			}
		})
	}
}

func TestSarifParser_LogicalLocations(t *testing.T) {
	logical := `{"logicalLocations":[{"fullyQualifiedName":"example.Function","kind":"function"}]}`
	physical := `{"physicalLocation":{"artifactLocation":{"uri":"main.go"},"region":{"startLine":3}}}`
	for _, related := range []bool{false, true} {
		t.Run(fmt.Sprintf("related=%v", related), func(t *testing.T) {
			locations, relatedLocations := logical, physical
			if related {
				locations, relatedLocations = physical, logical
			}
			input := fmt.Sprintf(`{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"example"}},"results":[{"message":{"text":"first"},"locations":[%s],"relatedLocations":[%s]},{"message":{"text":"second"},"locations":[%s]}]}]}`, locations, strings.Replace(relatedLocations, "{", `{"message":{"text":"related context"},`, 1), physical)
			diagnostics, err := NewSarifParser().Parse(strings.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}
			if len(diagnostics) != 2 {
				t.Fatalf("got %d diagnostics, want 2", len(diagnostics))
			}
			first := diagnostics[0]
			if first.GetMessage() != "first" || diagnostics[1].GetMessage() != "second" {
				t.Fatal("diagnostic messages were not preserved")
			}
			if len(first.GetRelatedLocations()) != 1 {
				t.Fatalf("got %d related locations, want 1", len(first.GetRelatedLocations()))
			}
			if first.GetRelatedLocations()[0].GetMessage() != "related context" {
				t.Error("related-location message was not preserved")
			}
			logicalLocation := first.GetLocation()
			physicalLocation := first.GetRelatedLocations()[0].GetLocation()
			if related {
				logicalLocation, physicalLocation = physicalLocation, logicalLocation
			}
			if logicalLocation != nil {
				t.Errorf("logical-only location = %v, want nil", logicalLocation)
			}
			if physicalLocation.GetPath() != "main.go" || physicalLocation.GetRange().GetStart().GetLine() != 3 {
				t.Errorf("physical location = %v, want main.go:3", physicalLocation)
			}
			if diagnostics[1].GetLocation().GetPath() != "main.go" {
				t.Error("subsequent physical diagnostic was not preserved")
			}
		})
	}
}

func TestSarifParser_NoLocations(t *testing.T) {
	input := `{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"scanner"}},"results":[{"message":{"text":"Project-wide finding"},"level":"warning"}]}]}`
	got, err := NewSarifParser().Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d diagnostics, want 1", len(got))
	}
	if got[0].GetMessage() != "Project-wide finding" || got[0].GetLocation() != nil {
		t.Fatalf("unexpected diagnostic: %v", got[0])
	}
}

// gosec writes relative artifact URIs as plain paths without any escaping.
func TestSarifParser_UnescapedRelativeURI(t *testing.T) {
	tests := []struct {
		uri  string
		want string
	}{
		{uri: "100%.go", want: "100%.go"},
		{uri: "C#/a.go", want: "C#/a.go"},
		{uri: "q?x.go", want: "q?x.go"},
		{uri: "dir with space/a.go", want: "dir with space/a.go"},
		{uri: "dir%20with%20space/a.go", want: "dir with space/a.go"},
		{uri: "sub/%C3%BCn%C3%AF/a.go", want: "sub/ünï/a.go"},
		{uri: "sub/ünï/a.go", want: "sub/ünï/a.go"},
	}
	for _, tt := range tests {
		t.Run(tt.uri, func(t *testing.T) {
			uri, err := json.Marshal(tt.uri)
			if err != nil {
				t.Fatal(err)
			}
			input := `{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"gosec"}},"results":[{"ruleId":"G401","level":"error","message":{"text":"Use of weak cryptographic primitive"},"locations":[{"physicalLocation":{"artifactLocation":{"uri":` + string(uri) + `},"region":{"startLine":8,"startColumn":7}}}]}]}]}`
			got, err := NewSarifParser().Parse(strings.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 {
				t.Fatalf("got %d diagnostics, want 1", len(got))
			}
			if path := filepath.ToSlash(got[0].GetLocation().GetPath()); path != tt.want {
				t.Errorf("path = %q, want %q", path, tt.want)
			}
			if line := got[0].GetLocation().GetRange().GetStart().GetLine(); line != 8 {
				t.Errorf("line = %d, want 8", line)
			}
		})
	}
}
