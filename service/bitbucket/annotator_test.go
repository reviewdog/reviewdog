package bitbucket

import (
	"context"
	"fmt"
	"testing"

	"github.com/reviewdog/reviewdog/filter"
	"github.com/reviewdog/reviewdog/proto/rdf"

	"github.com/reviewdog/reviewdog"

	"github.com/stretchr/testify/suite"
)

type AnnotatorTestSuite struct {
	suite.Suite
	cli   *MockAPIClient
	owner string
	repo  string
	sha   string
}

func (s *AnnotatorTestSuite) SetupTest() {
	s.cli = &MockAPIClient{}
	s.owner = "test-owner"
	s.repo = "test-repo"
	s.sha = "test-commit"
}

// Empty runners list, no comments
func (s *AnnotatorTestSuite) TestEmptyRunnersList() {
	ctx, annotator := s.createAnnotator(nil)

	err := annotator.Flush(ctx)
	s.Require().NoError(err)
	s.cli.AssertExpectations(s.T())
}

// Predefined runners list, and no comments
func (s *AnnotatorTestSuite) TestNoComments() {
	runners := []string{"runner1", "runner2"}
	ctx, annotator := s.createAnnotator(runners)

	for _, runner := range runners {
		s.assumeReportCreated(ctx, runner, reportResultPassed)
	}

	err := annotator.Flush(ctx)

	s.Require().NoError(err)
	s.cli.AssertExpectations(s.T())
}

// Predefined runners list, and one comment
func (s *AnnotatorTestSuite) TestOneComment() {
	runners := []string{"runner1", "runner2"}
	comments := []*reviewdog.Comment{
		s.buildComment(runners[1], 1),
	}

	ctx, annotator := s.createAnnotator(runners)
	s.setupExpectedAPICalls(ctx, runners, comments)

	for _, comment := range comments {
		err := annotator.Post(ctx, comment)
		s.Require().NoError(err)
	}

	err := annotator.Flush(ctx)

	s.Require().NoError(err)
	s.cli.AssertExpectations(s.T())
}

// Project mode flushes once for every runner. A completed runner must not
// discard the annotation buffer needed by the runner that follows it.
func (s *AnnotatorTestSuite) TestFlushesProjectRunnersIndependently() {
	runners := []string{"runner1", "runner2"}
	ctx, annotator := s.createAnnotator(runners)

	annotator.SetTool(runners[0], "")
	s.assumeReportCreated(ctx, runners[0], reportResultPassed)
	s.Require().NoError(annotator.Flush(ctx))

	comment := s.buildComment(runners[1], 1)
	annotator.SetTool(runners[1], "")
	s.assumeReportCreated(ctx, runners[1], reportResultFailed)
	s.assumeAnnotationsCreated(ctx, runners[1], []*reviewdog.Comment{comment})
	s.Require().NoError(annotator.Post(ctx, comment))
	s.Require().NoError(annotator.Flush(ctx))

	s.cli.AssertExpectations(s.T())
}

// Predefined runners list, and duplicated comment
func (s *AnnotatorTestSuite) TestDuplicateComments() {
	runners := []string{"runner1", "runner2"}
	comments := []*reviewdog.Comment{
		s.buildComment(runners[1], 1),
		s.buildComment(runners[1], 1),
	}

	ctx, annotator := s.createAnnotator(runners)
	s.setupExpectedAPICalls(ctx, runners, comments)

	for _, comment := range comments {
		err := annotator.Post(ctx, comment)
		s.Require().NoError(err)
	}

	err := annotator.Flush(ctx)

	s.Require().NoError(err)
	s.cli.AssertExpectations(s.T())
}

// Two runners reporting the same diagnostic each get it in their own report.
// See #2826.
func (s *AnnotatorTestSuite) TestSameDiagnosticFromTwoRunners() {
	runners := []string{"runner1", "runner2"}
	comments := []*reviewdog.Comment{
		s.buildComment(runners[0], 1),
		s.buildComment(runners[1], 1),
	}

	ctx, annotator := s.createAnnotator(runners)
	s.setupExpectedAPICalls(ctx, runners, comments)

	for _, comment := range comments {
		s.Require().NoError(annotator.Post(ctx, comment))
	}

	s.Require().NoError(annotator.Flush(ctx))
	s.cli.AssertExpectations(s.T())
}

// Predefined runners list, and duplicated comment
func (s *AnnotatorTestSuite) TestManyComments() {
	runners := []string{"runner1", "runner2"}

	comments := make([]*reviewdog.Comment, 333)
	for idx := 0; idx < 333; idx++ {
		comments[idx] = s.buildComment(runners[1], int32(idx))
	}

	ctx, annotator := s.createAnnotator(runners)
	s.setupExpectedAPICalls(ctx, runners, comments)

	for _, comment := range comments {
		err := annotator.Post(ctx, comment)
		s.Require().NoError(err)
	}

	err := annotator.Flush(ctx)

	s.Require().NoError(err)
	s.cli.AssertExpectations(s.T())
}

// More comments than a report can hold: only the first maxAnnotationsPerReport
// are posted, because Bitbucket rejects the request that goes over the limit.
func (s *AnnotatorTestSuite) TestMoreCommentsThanReportLimit() {
	runners := []string{"runner1", "runner2"}

	comments := make([]*reviewdog.Comment, maxAnnotationsPerReport+1)
	for idx := range comments {
		comments[idx] = s.buildComment(runners[1], int32(idx))
	}

	ctx, annotator := s.createAnnotator(runners)
	s.assumeReportCreated(ctx, runners[0], reportResultPassed)
	s.assumeTruncatedReportCreated(ctx, runners[1], len(comments))
	s.assumeAnnotationsCreatedInBatches(ctx, runners[1], comments[:maxAnnotationsPerReport])

	for _, comment := range comments {
		s.Require().NoError(annotator.Post(ctx, comment))
	}

	s.Require().NoError(annotator.Flush(ctx))
	s.cli.AssertExpectations(s.T())
	s.cli.AssertNumberOfCalls(s.T(), "CreateOrUpdateAnnotations", maxAnnotationsPerReport/annotationsBatchSize)
}

func (s *AnnotatorTestSuite) TestReportLimitKeepsMostSevereComments() {
	runners := []string{"runner1"}

	// INFO comments up to the limit, then a WARNING and two ERRORs.
	var comments []*reviewdog.Comment
	for idx := range maxAnnotationsPerReport {
		comments = append(comments, s.buildCommentWithSeverity(runners[0], int32(idx), rdf.Severity_INFO))
	}
	warning := s.buildCommentWithSeverity(runners[0], maxAnnotationsPerReport, rdf.Severity_WARNING)
	error1 := s.buildCommentWithSeverity(runners[0], maxAnnotationsPerReport+1, rdf.Severity_ERROR)
	error2 := s.buildCommentWithSeverity(runners[0], maxAnnotationsPerReport+2, rdf.Severity_ERROR)
	comments = append(comments, warning, error1, error2)

	// ERRORs first, then the WARNING, then INFOs in their original order.
	expected := append([]*reviewdog.Comment{error1, error2, warning}, comments[:maxAnnotationsPerReport-3]...)

	ctx, annotator := s.createAnnotator(runners)
	s.assumeTruncatedReportCreated(ctx, runners[0], len(comments))
	s.assumeAnnotationsCreatedInBatches(ctx, runners[0], expected)

	for _, comment := range comments {
		s.Require().NoError(annotator.Post(ctx, comment))
	}

	s.Require().NoError(annotator.Flush(ctx))
	s.cli.AssertExpectations(s.T())
}

func (s *AnnotatorTestSuite) createAnnotator(runners []string) (context.Context, *ReportAnnotator) {
	ctx := context.Background()

	for _, runner := range runners {
		s.assumeReportCreated(ctx, runner, reportResultPending)
	}

	annotator := NewReportAnnotator(s.cli, s.owner, s.repo, s.sha, runners)

	return ctx, annotator
}

func (s *AnnotatorTestSuite) setupExpectedAPICalls(
	ctx context.Context,
	runners []string,
	comments []*reviewdog.Comment,
) {
	commentsMap := s.splitComments(comments)

	for _, runner := range runners {
		expResult := reportResultPassed
		if len(commentsMap[runner]) > 0 {
			expResult = reportResultFailed
		}
		s.assumeReportCreated(ctx, runner, expResult)
		s.assumeAnnotationsCreatedInBatches(ctx, runner, commentsMap[runner])
	}
}

func (s *AnnotatorTestSuite) assumeAnnotationsCreatedInBatches(
	ctx context.Context,
	runner string,
	comments []*reviewdog.Comment,
) {
	for start, annCount := 0, len(comments); start < annCount; start += annotationsBatchSize {
		end := start + annotationsBatchSize

		if end > annCount {
			end = annCount
		}

		s.assumeAnnotationsCreated(ctx, runner, comments[start:end])
	}
}

func (s *AnnotatorTestSuite) assumeTruncatedReportCreated(ctx context.Context, runner string, total int) {
	report := s.buildReportReq(runner, reportResultFailed)
	report.Details += fmt.Sprintf(" It found %d issues; the %d most severe are shown.", total, maxAnnotationsPerReport)
	s.cli.On("CreateOrUpdateReport", ctx, report).Return(nil).Once()
}

func (s *AnnotatorTestSuite) assumeReportCreated(ctx context.Context, runner string, status string) {
	s.cli.On("CreateOrUpdateReport", ctx, s.buildReportReq(runner, status)).Return(nil).Once()
}

func (s *AnnotatorTestSuite) assumeAnnotationsCreated(
	ctx context.Context,
	runner string,
	comments []*reviewdog.Comment,
) {
	s.cli.On("CreateOrUpdateAnnotations", ctx, s.buildAnnotationsRequest(runner, comments)).Return(nil).Once()
}

func (s *AnnotatorTestSuite) buildReportReq(runner string, result string) *ReportRequest {
	report := &ReportRequest{
		ReportID:   reportID(runner, reporter),
		Owner:      s.owner,
		Repository: s.repo,
		Commit:     s.sha,
		Type:       reportTypeBug,
		Title:      reportTitle(runner, reporter),
		Reporter:   reporter,
		Result:     result,
		LogoURL:    logoURL,
	}

	switch result {
	case reportResultPassed:
		report.Details = "Great news! Reviewdog couldn't spot any issues!"
	case reportResultPending:
		report.Details = "Please wait for Reviewdog to finish checking your code for issues."
	default:
		report.Details = "Woof-Woof! This report generated for you by reviewdog."
	}

	return report
}

func (s *AnnotatorTestSuite) buildAnnotationsRequest(runner string, comments []*reviewdog.Comment) *AnnotationsRequest {
	return &AnnotationsRequest{
		Owner:      s.owner,
		Repository: s.repo,
		Commit:     s.sha,
		ReportID:   reportID(runner, reporter),
		Comments:   comments,
	}
}

func (s *AnnotatorTestSuite) buildComment(toolName string, line int32) *reviewdog.Comment {
	return &reviewdog.Comment{
		ToolName: toolName,
		Result: &filter.FilteredDiagnostic{
			Diagnostic: &rdf.Diagnostic{
				Location: &rdf.Location{
					Path: "main.go",
					Range: &rdf.Range{Start: &rdf.Position{
						Line: line,
					}},
				},
				Message: "test message",
			},
		},
	}
}

func (s *AnnotatorTestSuite) buildCommentWithSeverity(toolName string, line int32, severity rdf.Severity) *reviewdog.Comment {
	comment := s.buildComment(toolName, line)
	comment.Result.Diagnostic.Severity = severity
	return comment
}

func (s *AnnotatorTestSuite) splitComments(comments []*reviewdog.Comment) map[string][]*reviewdog.Comment {
	commentsMap := make(map[string][]*reviewdog.Comment)
	duplicates := make(map[string]struct{})

	for _, comment := range comments {
		key := comment.ToolName + "\x00" + externalIDFromDiagnostic(comment.Result.Diagnostic)
		if _, exist := duplicates[key]; !exist {
			commentsMap[comment.ToolName] = append(commentsMap[comment.ToolName], comment)
			duplicates[key] = struct{}{}
		}
	}

	return commentsMap
}

func TestAnnotatorTestSuite(t *testing.T) {
	suite.Run(t, &AnnotatorTestSuite{})
}
