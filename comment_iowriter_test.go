package reviewdog

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/reviewdog/reviewdog/filter"
	"github.com/reviewdog/reviewdog/proto/rdf"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestUnifiedCommentWriter_Post(t *testing.T) {
	tests := []struct {
		in   *Comment
		want string
	}{
		{
			in: &Comment{
				Result: &filter.FilteredDiagnostic{
					Diagnostic: &rdf.Diagnostic{
						Location: &rdf.Location{Path: "/path/to/file"},
						Message:  "message",
					},
				},
				ToolName: "tool name",
			},
			want: `/path/to/file: [tool name] message`,
		},
		{
			in: &Comment{
				Result: &filter.FilteredDiagnostic{
					Diagnostic: &rdf.Diagnostic{
						Location: &rdf.Location{
							Path: "/path/to/file",
							Range: &rdf.Range{Start: &rdf.Position{
								Column: 14,
							}},
						},
						Message: "message",
					},
				},
				ToolName: "tool name",
			},
			want: `/path/to/file: [tool name] message`,
		},
		{
			in: &Comment{
				Result: &filter.FilteredDiagnostic{
					Diagnostic: &rdf.Diagnostic{
						Location: &rdf.Location{
							Path: "/path/to/file",
							Range: &rdf.Range{Start: &rdf.Position{
								Line: 14,
							}},
						},
						Message: "message",
					},
				},
				ToolName: "tool name",
			},
			want: `/path/to/file:14: [tool name] message`,
		},
		{
			in: &Comment{
				Result: &filter.FilteredDiagnostic{
					Diagnostic: &rdf.Diagnostic{
						Location: &rdf.Location{
							Path: "/path/to/file",
							Range: &rdf.Range{Start: &rdf.Position{
								Line:   14,
								Column: 7,
							}},
						},
						Message: "line1\nline2",
					},
				},
				ToolName: "tool name",
			},
			want: `/path/to/file:14:7: [tool name] line1
line2`,
		},
	}
	for _, tt := range tests {
		buf := new(bytes.Buffer)
		mc := NewUnifiedCommentWriter(buf)
		if err := mc.Post(context.Background(), tt.in); err != nil {
			t.Error(err)
			continue
		}
		if got := strings.Trim(buf.String(), "\n"); got != tt.want {
			t.Errorf("UnifiedCommentWriter_Post(%v) = \n%v\nwant:\n%v", tt.in, got, tt.want)
		}
	}
}

func TestRDJSONLCommentWriter_Post(t *testing.T) {
	tests := []struct {
		in   *Comment
		want string
	}{
		{
			in: &Comment{
				Result: &filter.FilteredDiagnostic{
					Diagnostic: &rdf.Diagnostic{
						Location:       &rdf.Location{Path: "/path/to/file"},
						Message:        "message",
						OriginalOutput: "original output",
					},
				},
				ToolName: "tool name",
			},
			want: `{"message":"message","location":{"path":"/path/to/file"},"source":{"name":"tool name"}}`,
		},
		{
			in: &Comment{
				Result: &filter.FilteredDiagnostic{
					Diagnostic: &rdf.Diagnostic{
						Location: &rdf.Location{
							Path: "/path/to/file",
							Range: &rdf.Range{Start: &rdf.Position{
								Column: 14,
							}},
						},
						Message: "message",
					},
				},
			},
			want: `{"message":"message","location":{"path":"/path/to/file","range":{"start":{"column":14}}}}`,
		},
		{
			in: &Comment{
				Result: &filter.FilteredDiagnostic{
					Diagnostic: &rdf.Diagnostic{
						Location: &rdf.Location{
							Path: "/path/to/file",
							Range: &rdf.Range{Start: &rdf.Position{
								Column: 14,
							}},
						},
						Message: "message",
						Source: &rdf.Source{
							Name: "tool name in Diagnostic",
							Url:  "tool url",
						},
					},
				},
			},
			want: `{"message":"message","location":{"path":"/path/to/file","range":{"start":{"column":14}}},"source":{"name":"tool name in Diagnostic","url":"tool url"}}`,
		},
	}
	for _, tt := range tests {
		buf := new(bytes.Buffer)
		cw := NewRDJSONLCommentWriter(buf)
		if err := cw.Post(context.Background(), tt.in); err != nil {
			t.Error(err)
			continue
		}
		if got := strings.ReplaceAll(strings.Trim(buf.String(), "\n"), `, "`, `,"`); got != tt.want {
			t.Errorf("RDJSONLCommentWriter.Post(%v) = \n%v\nwant:\n%v", tt.in, got, tt.want)
		}
	}
}

func TestRDJSONCommentWriter_Post(t *testing.T) {
	comments := []*Comment{
		{
			Result: &filter.FilteredDiagnostic{
				Diagnostic: &rdf.Diagnostic{
					Location:       &rdf.Location{Path: "/path/to/file"},
					Message:        "message",
					OriginalOutput: "original output",
				},
			},
			ToolName: "tool name",
		},
		{
			Result: &filter.FilteredDiagnostic{
				Diagnostic: &rdf.Diagnostic{
					Location: &rdf.Location{
						Path: "/path/to/file",
						Range: &rdf.Range{Start: &rdf.Position{
							Column: 14,
						}},
					},
					Message: "message",
				},
			},
		},
		{
			Result: &filter.FilteredDiagnostic{
				Diagnostic: &rdf.Diagnostic{
					Location: &rdf.Location{
						Path: "/path/to/file",
						Range: &rdf.Range{Start: &rdf.Position{
							Column: 14,
						}},
					},
					Message: "message",
					Source: &rdf.Source{
						Name: "tool name in Diagnostic",
						Url:  "tool url",
					},
				},
			},
		},
	}
	buf := new(bytes.Buffer)
	cw := NewRDJSONCommentWriter(buf, "tool name [constructor]")
	for _, c := range comments {
		if err := cw.Post(context.Background(), c); err != nil {
			t.Error(err)
		}
	}
	if err := cw.Flush(context.Background()); err != nil {
		t.Error(err)
	}
	want := `{
  "diagnostics": [
    {
      "message": "message",
      "location": {
        "path": "/path/to/file"
      },
      "source": {
        "name": "tool name"
      }
    },
    {
      "message": "message",
      "location": {
        "path": "/path/to/file",
        "range": {
          "start": {
            "column": 14
          }
        }
      }
    },
    {
      "message": "message",
      "location": {
        "path": "/path/to/file",
        "range": {
          "start": {
            "column": 14
          }
        }
      },
      "source": {
        "name": "tool name in Diagnostic",
        "url": "tool url"
      }
    }
  ],
  "source": {
    "name": "tool name [constructor]"
  }
}`
	re := regexp.MustCompile(`:\s+`)
	got := re.ReplaceAllString(strings.TrimSpace(buf.String()), ":")
	if got != re.ReplaceAllString(strings.TrimSpace(want), ":") {
		t.Errorf("got\n%v\nwant:\n%v", got, want)
	}
}

func TestRDJSONCommentWriter_Post_source(t *testing.T) {
	tests := []struct {
		name     string
		toolName string
		source   *rdf.Source
		want     *rdf.Source
	}{
		{name: "same tool as the result", toolName: "lint"},
		{name: "no tool name"},
		{name: "another tool", toolName: "runner", want: &rdf.Source{Name: "runner"}},
		{name: "keep source URL", toolName: "runner", source: &rdf.Source{Url: "url"}, want: &rdf.Source{Name: "runner", Url: "url"}},
		{name: "keep source name", toolName: "runner", source: &rdf.Source{Name: "original"}, want: &rdf.Source{Name: "original"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			cw := NewRDJSONCommentWriter(&buf, "lint")
			c := &Comment{
				Result:   &filter.FilteredDiagnostic{Diagnostic: &rdf.Diagnostic{Message: "message", Source: tt.source}},
				ToolName: tt.toolName,
			}
			if err := cw.Post(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			if err := cw.Flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			var result rdf.DiagnosticResult
			if err := protojson.Unmarshal(buf.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if got := result.GetDiagnostics()[0].GetSource(); !proto.Equal(got, tt.want) {
				t.Errorf("got source %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSARIFCommentWriter_Post(t *testing.T) {
	comments := []*Comment{
		{
			Result: &filter.FilteredDiagnostic{
				Diagnostic: &rdf.Diagnostic{
					Location: &rdf.Location{Path: "/path/to/file"},
					Message:  "message",
				},
			},
			ToolName: "tool name",
		},
		{
			Result: &filter.FilteredDiagnostic{
				Diagnostic: &rdf.Diagnostic{
					Location: &rdf.Location{
						Path: "/path/to/file",
						Range: &rdf.Range{Start: &rdf.Position{
							Column: 14,
						}},
					},
					Message: "message",
				},
			},
		},
		{
			Result: &filter.FilteredDiagnostic{
				Diagnostic: &rdf.Diagnostic{
					Location: &rdf.Location{
						Path: "/path/to/file",
						Range: &rdf.Range{Start: &rdf.Position{
							Column: 14,
						}},
					},
					Message: "message",
					Source: &rdf.Source{
						Name: "tool name in Diagnostic",
						Url:  "tool url",
					},
				},
			},
		},
	}
	buf := new(bytes.Buffer)
	cw := NewSARIFCommentWriter(buf, "tool name [constructor]")
	for _, c := range comments {
		if err := cw.Post(context.Background(), c); err != nil {
			t.Error(err)
		}
	}
	if err := cw.Flush(context.Background()); err != nil {
		t.Error(err)
	}
	want := `
{
  "$schema": "https://docs.oasis-open.org/sarif/sarif/v2.1.0/errata01/os/schemas/sarif-schema-2.1.0.json",
  "runs": [
    {
      "results": [
        {
          "locations": [
            {
              "physicalLocation": {
                "artifactLocation": {
                  "uri": "/path/to/file"
                },
                "region": {}
              }
            }
          ],
          "message": {
            "text": "message"
          }
        },
        {
          "locations": [
            {
              "physicalLocation": {
                "artifactLocation": {
                  "uri": "/path/to/file"
                },
                "region": {
                  "startColumn": 14
                }
              }
            }
          ],
          "message": {
            "text": "message"
          }
        },
        {
          "locations": [
            {
              "physicalLocation": {
                "artifactLocation": {
                  "uri": "/path/to/file"
                },
                "region": {
                  "startColumn": 14
                }
              }
            }
          ],
          "message": {
            "text": "message"
          }
        }
      ],
      "tool": {
        "driver": {
          "name": "tool name [constructor]"
        }
      }
    }
  ],
  "version": "2.1.0"
}`
	got := strings.TrimSpace(buf.String())
	if got != strings.TrimSpace(want) {
		t.Errorf("got\n%v\nwant:\n%v", got, want)
	}
}
