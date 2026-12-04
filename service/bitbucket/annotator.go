package bitbucket

import (
	"context"
	"fmt"
	"log"
	"slices"
	"sync"

	"github.com/reviewdog/reviewdog"
	"github.com/reviewdog/reviewdog/proto/rdf"
)

var _ reviewdog.CommentService = &ReportAnnotator{}

const (
	// avatar from https://github.com/apps/reviewdog
	logoURL  = "https://avatars1.githubusercontent.com/in/12131"
	reporter = "reviewdog"
	// max amount of annotations in one batch call
	annotationsBatchSize = 100
	// max amount of annotations in one report. On Bitbucket Cloud the limit is
	// fixed. On Bitbucket Data Center an admin can change it with
	// plugin.bitbucket-code-insights.annotations.max; this is its default.
	maxAnnotationsPerReport = 1000
)

// ReportAnnotator is a comment service for Bitbucket Code Insights reports.
//
// Cloud API:
//
//	https://developer.atlassian.com/bitbucket/api/2/reference/resource/repositories/%7Bworkspace%7D/%7Brepo_slug%7D/commit/%7Bcommit%7D/reports/%7BreportId%7D/annotations#post
//	POST /2.0/repositories/{username}/{repo_slug}/commit/{commit}/reports/{reportId}/annotations
//
// Server API:
//
//	https://docs.atlassian.com/bitbucket-server/rest/5.15.0/bitbucket-code-insights-rest.html#idm288218233536
//	/rest/insights/1.0/projects/{projectKey}/repos/{repositorySlug}/commits/{commitId}/reports/{key}/annotations
type ReportAnnotator struct {
	cli         APIClient
	sha         string
	owner, repo string

	muAnnotations sync.Mutex
	activeTool    string
	// store annotations in map per tool name
	// so we can create report per tool
	comments map[string][]*reviewdog.Comment

	// external IDs already queued, per tool name. Each tool has a report of
	// its own, so the same diagnostic from two tools is two annotations.
	duplicates map[string]map[string]struct{}
}

// NewReportAnnotator creates new Bitbucket ReportRequest Annotator
func NewReportAnnotator(cli APIClient, owner, repo, sha string, runners []string) *ReportAnnotator {
	r := &ReportAnnotator{
		cli:        cli,
		sha:        sha,
		owner:      owner,
		repo:       repo,
		comments:   make(map[string][]*reviewdog.Comment, len(runners)),
		duplicates: map[string]map[string]struct{}{},
	}

	// pre populate map of annotations, so we still create passed (green) report
	// if no issues found from the specific tool
	for _, runner := range runners {
		if len(runner) == 0 {
			continue
		}
		r.comments[runner] = []*reviewdog.Comment{}
		// create Pending report for each tool
		_ = r.createOrUpdateReport(
			context.Background(),
			reportID(runner, reporter),
			reportTitle(runner, reporter),
			reportResultPending,
			"",
		)
	}

	return r
}

// Post accepts a comment and holds it. Flush method actually posts comments to
// Bitbucket in batch.
func (r *ReportAnnotator) Post(_ context.Context, c *reviewdog.Comment) error {
	r.muAnnotations.Lock()
	defer r.muAnnotations.Unlock()

	// deduplicate event, because some reporters might report
	// it twice, and bitbucket api will complain on duplicated
	// external id of annotation. The check is per tool: another tool reporting
	// the same diagnostic posts to its own report.
	seen, ok := r.duplicates[c.ToolName]
	if !ok {
		seen = map[string]struct{}{}
		r.duplicates[c.ToolName] = seen
	}
	commentID := externalIDFromDiagnostic(c.Result.Diagnostic)
	if _, exist := seen[commentID]; !exist {
		r.comments[c.ToolName] = append(r.comments[c.ToolName], c)
		seen[commentID] = struct{}{}
	}

	return nil
}

func (*ReportAnnotator) ShouldPrependGitRelDir() bool { return true }

// SetTool selects the project runner whose results the next Flush call publishes.
func (r *ReportAnnotator) SetTool(toolName, _ string) {
	r.muAnnotations.Lock()
	defer r.muAnnotations.Unlock()
	r.activeTool = toolName
}

// Flush posts comments which has not been posted yet.
func (r *ReportAnnotator) Flush(ctx context.Context) error {
	r.muAnnotations.Lock()
	defer r.muAnnotations.Unlock()
	defer func() {
		r.comments = make(map[string][]*reviewdog.Comment)
		r.activeTool = ""
	}()

	if r.activeTool != "" {
		return r.flushTool(ctx, r.activeTool, r.comments[r.activeTool])
	}

	// create/update/annotate report per tool
	for tool, comments := range r.comments {
		if err := r.flushTool(ctx, tool, comments); err != nil {
			return err
		}
	}

	return nil
}

func (r *ReportAnnotator) flushTool(
	ctx context.Context,
	tool string,
	comments []*reviewdog.Comment,
) error {
	reportID := reportID(tool, reporter)
	title := reportTitle(tool, reporter)
	if len(comments) == 0 {
		// if no annotation, create Passed report
		return r.createOrUpdateReport(ctx, reportID, title, reportResultPassed, "")
	}

	// Bitbucket rejects the annotations request that would take a report
	// above its limit, so only post as many annotations as a report can hold.
	var truncatedDetails string
	if total := len(comments); total > maxAnnotationsPerReport {
		comments = mostSevere(comments, maxAnnotationsPerReport)
		log.Printf("reviewdog: %s reported %d annotations, but a Bitbucket Code Insights report can hold %d; "+
			"the %d least severe were left out", tool, total, maxAnnotationsPerReport, total-maxAnnotationsPerReport)
		truncatedDetails = fmt.Sprintf(" It found %d issues; the %d most severe are shown.", total, maxAnnotationsPerReport)
	}

	// create report or update report first, with the failed status
	if err := r.createOrUpdateReport(ctx, reportID, title, reportResultFailed, truncatedDetails); err != nil {
		return err
	}

	// send comments in batches, because of the api max payload size limit
	for start, annCount := 0, len(comments); start < annCount; start += annotationsBatchSize {
		end := start + annotationsBatchSize

		if end > annCount {
			end = annCount
		}

		req := &AnnotationsRequest{
			Owner:      r.owner,
			Repository: r.repo,
			Commit:     r.sha,
			ReportID:   reportID,
			Comments:   comments[start:end],
		}

		err := r.cli.CreateOrUpdateAnnotations(ctx, req)
		if err != nil {
			return fmt.Errorf("failed to post annotations: %w", err)
		}
	}

	return nil
}

// mostSevere returns the n most severe comments, ERROR first, then WARNING,
// then INFO and unknown severity. Comments of the same severity keep their order.
func mostSevere(comments []*reviewdog.Comment, n int) []*reviewdog.Comment {
	sorted := slices.Clone(comments)
	slices.SortStableFunc(sorted, func(a, b *reviewdog.Comment) int {
		return severityRank(a) - severityRank(b)
	})
	return sorted[:n]
}

func severityRank(c *reviewdog.Comment) int {
	switch c.Result.Diagnostic.GetSeverity() {
	case rdf.Severity_ERROR:
		return 0
	case rdf.Severity_WARNING:
		return 1
	default:
		return 2
	}
}

// createOrUpdateReport creates or updates the report for a tool. extraDetails is
// appended to the details of a failed report.
func (r *ReportAnnotator) createOrUpdateReport(ctx context.Context, id, title, reportStatus, extraDetails string) error {
	req := &ReportRequest{
		ReportID:   id,
		Owner:      r.owner,
		Repository: r.repo,
		Commit:     r.sha,
		Type:       reportTypeBug,
		Title:      title,
		Reporter:   reporter,
		Result:     reportStatus,
		LogoURL:    logoURL,
	}

	switch reportStatus {
	case reportResultPassed:
		req.Details = "Great news! Reviewdog couldn't spot any issues!"
	case reportResultPending:
		req.Details = "Please wait for Reviewdog to finish checking your code for issues."
	default:
		req.Details = "Woof-Woof! This report generated for you by reviewdog."
		req.Details += extraDetails
	}

	return r.cli.CreateOrUpdateReport(ctx, req)
}
