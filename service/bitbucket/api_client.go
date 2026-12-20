package bitbucket

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/reviewdog/reviewdog"
)

// ReportRequest is an object that represent parameters used to create/update report
type ReportRequest struct {
	Owner      string
	Repository string
	Commit     string
	ReportID   string
	Type       string
	Title      string
	Reporter   string
	Result     string
	Details    string
	LogoURL    string
}

// AnnotationsRequest is an object that represent parameters used to create/update annotations
type AnnotationsRequest struct {
	Owner      string
	Repository string
	Commit     string
	ReportID   string
	Comments   []*reviewdog.Comment
}

// APIClient is client for Bitbucket Code Insights API
type APIClient interface {

	// CreateOrUpdateReport creates or updates specified report
	CreateOrUpdateReport(ctx context.Context, req *ReportRequest) error

	// CreateOrUpdateAnnotations creates or updates annotations
	CreateOrUpdateAnnotations(ctx context.Context, req *AnnotationsRequest) error
}

// UnexpectedResponseError is triggered when we have unexpected response from Code Insights API
type UnexpectedResponseError struct {
	Code int
	Body []byte
}

// maxErrorBodyLen limits how much of a response body goes into an error
// message, so that an HTML error page from a proxy doesn't fill the CI log.
const maxErrorBodyLen = 4096

func (e UnexpectedResponseError) Error() string {
	msg := fmt.Sprintf("received unexpected %d code from Bitbucket API", e.Code)

	if len(e.Body) > maxErrorBodyLen {
		msg += " with message:\n" + string(e.Body[:maxErrorBodyLen]) +
			fmt.Sprintf("... (%d more bytes)", len(e.Body)-maxErrorBodyLen)
	} else if len(e.Body) > 0 {
		msg += " with message:\n" + string(e.Body)
	}

	return msg
}

// httpErrorFromAPIError returns an UnexpectedResponseError with the response
// body when err is the error a generated client returns for an HTTP error
// status. The generated clients return an error for any status >= 300 and keep
// the body, which holds Bitbucket's error message, in it. A client also returns
// an error when it can't decode a successful response; that one is left alone.
//
// It matches on the Body method rather than the concrete GenericOpenAPIError
// type, which some openapi-generator versions return by value and others by
// pointer.
func httpErrorFromAPIError(err error, resp *http.Response) (UnexpectedResponseError, bool) {
	var bodyErr interface{ Body() []byte }
	if resp == nil || resp.StatusCode < http.StatusMultipleChoices || !errors.As(err, &bodyErr) {
		return UnexpectedResponseError{}, false
	}

	return UnexpectedResponseError{Code: resp.StatusCode, Body: bodyErr.Body()}, true
}
