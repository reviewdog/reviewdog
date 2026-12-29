package project

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/reviewdog/reviewdog"
	"github.com/reviewdog/reviewdog/filter"
)

func TestRun_singleReportForAllRunners(t *testing.T) {
	conf := &Config{Runner: map[string]*Runner{
		"a": {Cmd: "echo a.go:1:boom", Errorformat: []string{"%f:%l:%m"}},
		"b": {Cmd: "echo b.go:2:boom", Errorformat: []string{"%f:%l:%m"}},
	}}
	run := func(t *testing.T, cs reviewdog.CommentService, buf *bytes.Buffer, out any) {
		t.Helper()
		if err := Run(context.Background(), conf, nil, cs, &reviewdog.EmptyDiff{}, false, filter.ModeNoFilter, reviewdog.FailLevelDefault); err != nil {
			t.Fatal(err)
		}
		// Unmarshal fails if more than one document was written.
		if err := json.Unmarshal(buf.Bytes(), out); err != nil {
			t.Fatalf("%v:\n%s", err, buf)
		}
	}

	t.Run("rdjson", func(t *testing.T) {
		buf := &bytes.Buffer{}
		var got struct {
			Diagnostics []struct {
				Source   struct{ Name string }
				Location struct{ Path string }
			}
		}
		run(t, reviewdog.NewRDJSONCommentWriter(buf, ""), buf, &got)
		if len(got.Diagnostics) != 2 {
			t.Fatalf("got %d diagnostics, want 2:\n%s", len(got.Diagnostics), buf)
		}
		for _, d := range got.Diagnostics {
			if d.Location.Path != d.Source.Name+".go" {
				t.Errorf("path %q has source %q", d.Location.Path, d.Source.Name)
			}
		}
	})

	t.Run("sarif", func(t *testing.T) {
		buf := &bytes.Buffer{}
		var got struct {
			Runs []struct {
				Tool    struct{ Driver struct{ Name string } }
				Results []any
			}
		}
		run(t, reviewdog.NewSARIFCommentWriter(buf, ""), buf, &got)
		if len(got.Runs) != 2 {
			t.Fatalf("got %d runs, want 2:\n%s", len(got.Runs), buf)
		}
		for i, name := range []string{"a", "b"} {
			if r := got.Runs[i]; r.Tool.Driver.Name != name || len(r.Results) != 1 {
				t.Errorf("run %d: got tool %q with %d results, want %q with 1", i, r.Tool.Driver.Name, len(r.Results), name)
			}
		}
	})
}
