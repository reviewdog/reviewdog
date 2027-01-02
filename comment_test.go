package reviewdog

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/reviewdog/reviewdog/filter"
	"github.com/reviewdog/reviewdog/proto/rdf"
)

func TestMultiCommentService_Post(t *testing.T) {
	buf1 := new(bytes.Buffer)
	buf2 := new(bytes.Buffer)
	w := MultiCommentService(NewRawCommentWriter(buf1), NewRawCommentWriter(buf2))

	const want = "line1\nline2"

	c := &Comment{Result: &filter.FilteredDiagnostic{Diagnostic: &rdf.Diagnostic{OriginalOutput: want}}}
	if err := w.Post(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	if got := strings.Trim(buf1.String(), "\n"); got != want {
		t.Errorf("writer 1: got %v, want %v", got, want)
	}

	if got := strings.Trim(buf2.String(), "\n"); got != want {
		t.Errorf("writer 2: got %v, want %v", got, want)
	}

	if err := w.(BulkCommentService).Flush(context.Background()); err != nil {
		t.Errorf("MultiCommentService implements BulkCommentService and should not return error when any services implements it: %v", err)
	}
}

type fakeBulkCommentService struct {
	BulkCommentService
	calledFlush bool
}

func (f *fakeBulkCommentService) Flush(_ context.Context) error {
	f.calledFlush = true
	return nil
}

func TestMultiCommentService_Flush(t *testing.T) {
	f1 := &fakeBulkCommentService{}
	f2 := &fakeBulkCommentService{}
	w := MultiCommentService(f1, f2)
	if err := w.(BulkCommentService).Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !f1.calledFlush || !f2.calledFlush {
		t.Error("MultiCommentService_Flush should run Flush() for every services")
	}
}

type fakeFilteredCommentService struct {
	CommentService
	posted []*Comment
	err    error
}

func (f *fakeFilteredCommentService) PostFiltered(_ context.Context, c *Comment) error {
	f.posted = append(f.posted, c)
	return f.err
}

func TestMultiCommentService_PostFiltered(t *testing.T) {
	f1 := &fakeFilteredCommentService{}
	f2 := &fakeFilteredCommentService{}
	buf := new(bytes.Buffer)
	w := MultiCommentService(f1, NewRawCommentWriter(buf), f2)

	fc, ok := w.(FilteredCommentService)
	if !ok {
		t.Fatal("MultiCommentService should implement FilteredCommentService")
	}

	c := &Comment{Result: &filter.FilteredDiagnostic{Diagnostic: &rdf.Diagnostic{OriginalOutput: "filtered"}}}
	if err := fc.PostFiltered(context.Background(), c); err != nil {
		t.Fatalf("PostFiltered() unexpected error: %v", err)
	}

	if len(f1.posted) != 1 || f1.posted[0] != c {
		t.Errorf("service 1 posted = %v, want [%v]", f1.posted, c)
	}
	if len(f2.posted) != 1 || f2.posted[0] != c {
		t.Errorf("service 2 posted = %v, want [%v]", f2.posted, c)
	}
	if buf.Len() != 0 {
		t.Errorf("non-FilteredCommentService should not receive filtered comments, got %q", buf.String())
	}

	wantErr := errors.New("post filtered failed")
	f1.err = wantErr
	if err := fc.PostFiltered(context.Background(), c); !errors.Is(err, wantErr) {
		t.Errorf("PostFiltered() error = %v, want %v", err, wantErr)
	}
}
