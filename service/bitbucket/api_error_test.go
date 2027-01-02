package bitbucket

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	bbapi "github.com/reviewdog/go-bitbucket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reviewdog/reviewdog"
	"github.com/reviewdog/reviewdog/filter"
	"github.com/reviewdog/reviewdog/proto/rdf"
)

const apiErrorMessage = "The summary field cannot contain more than 450 characters"

// newTestServer answers DELETE with deleteStatus and every other method with
// status and body.
func newTestServer(t *testing.T, deleteStatus, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(deleteStatus)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newCloudTestClient(srv *httptest.Server) APIClient {
	return NewCloudAPIClientWithConfigurations(srv.Client(), bbapi.ServerConfiguration{URL: srv.URL})
}

func newServerTestContext(t *testing.T, srv *httptest.Server) context.Context {
	t.Helper()
	ctx, err := BuildServerAPIContext(context.Background(), srv.URL, "", "", "token")
	require.NoError(t, err)
	return ctx
}

func errorTestReport() *ReportRequest {
	return &ReportRequest{
		Owner:      "owner",
		Repository: "repo",
		Commit:     "sha",
		ReportID:   "report",
		Title:      "title",
		Result:     reportResultFailed,
	}
}

func errorTestAnnotations() *AnnotationsRequest {
	return &AnnotationsRequest{
		Owner:      "owner",
		Repository: "repo",
		Commit:     "sha",
		ReportID:   "report",
		Comments: []*reviewdog.Comment{{
			ToolName: "tool",
			Result: &filter.FilteredDiagnostic{Diagnostic: &rdf.Diagnostic{
				Location: &rdf.Location{Path: "main.go", Range: &rdf.Range{Start: &rdf.Position{Line: 1}}},
				Message:  "test message",
			}},
		}},
	}
}

func assertUnexpectedResponse(t *testing.T, err error, code int, message string) {
	t.Helper()
	require.Error(t, err)
	var respErr UnexpectedResponseError
	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, code, respErr.Code)
	assert.Contains(t, err.Error(), message)
}

func TestAPIClients_ErrorIncludesResponseBody(t *testing.T) {
	cloudBody := `{"type": "error", "error": {"message": "` + apiErrorMessage + `"}}`
	serverBody := `{"errors": [{"message": "` + apiErrorMessage + `"}]}`

	tests := []struct {
		name         string
		deleteStatus int
		status       int
		body         string
		call         func(t *testing.T, srv *httptest.Server) error
	}{
		{
			name: "cloud annotations", deleteStatus: http.StatusNoContent, status: http.StatusBadRequest, body: cloudBody,
			call: func(_ *testing.T, srv *httptest.Server) error {
				return newCloudTestClient(srv).CreateOrUpdateAnnotations(context.Background(), errorTestAnnotations())
			},
		},
		{
			name: "cloud report", deleteStatus: http.StatusNoContent, status: http.StatusBadRequest, body: cloudBody,
			call: func(_ *testing.T, srv *httptest.Server) error {
				return newCloudTestClient(srv).CreateOrUpdateReport(context.Background(), errorTestReport())
			},
		},
		{
			name: "server annotations 400", deleteStatus: http.StatusNoContent, status: http.StatusBadRequest, body: serverBody,
			call: func(t *testing.T, srv *httptest.Server) error {
				return NewServerAPIClient().CreateOrUpdateAnnotations(newServerTestContext(t, srv), errorTestAnnotations())
			},
		},
		{
			name: "server annotations 401", deleteStatus: http.StatusNoContent, status: http.StatusUnauthorized, body: serverBody,
			call: func(t *testing.T, srv *httptest.Server) error {
				return NewServerAPIClient().CreateOrUpdateAnnotations(newServerTestContext(t, srv), errorTestAnnotations())
			},
		},
		{
			name: "server annotations 404", deleteStatus: http.StatusNoContent, status: http.StatusNotFound, body: serverBody,
			call: func(t *testing.T, srv *httptest.Server) error {
				return NewServerAPIClient().CreateOrUpdateAnnotations(newServerTestContext(t, srv), errorTestAnnotations())
			},
		},
		{
			name: "server report", deleteStatus: http.StatusNoContent, status: http.StatusBadRequest, body: serverBody,
			call: func(t *testing.T, srv *httptest.Server) error {
				return NewServerAPIClient().CreateOrUpdateReport(newServerTestContext(t, srv), errorTestReport())
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTestServer(t, tt.deleteStatus, tt.status, tt.body)
			assertUnexpectedResponse(t, tt.call(t, srv), tt.status, apiErrorMessage)
		})
	}
}

func TestAPIClients_DeleteReportErrorIncludesResponseBody(t *testing.T) {
	body := `{"type": "error", "error": {"message": "` + apiErrorMessage + `"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	err := newCloudTestClient(srv).CreateOrUpdateReport(context.Background(), errorTestReport())
	assertUnexpectedResponse(t, err, http.StatusForbidden, apiErrorMessage)
	assert.Contains(t, err.Error(), "failed to delete code insights report")

	err = NewServerAPIClient().CreateOrUpdateReport(newServerTestContext(t, srv), errorTestReport())
	assertUnexpectedResponse(t, err, http.StatusForbidden, apiErrorMessage)
	assert.Contains(t, err.Error(), "failed to delete code insights report")
}

func TestAPIClients_NoResponseIsWrapped(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()

	err := newCloudTestClient(srv).CreateOrUpdateAnnotations(context.Background(), errorTestAnnotations())
	require.Error(t, err)
	assert.False(t, errors.As(err, &UnexpectedResponseError{}))
	assert.Contains(t, err.Error(), "bitbucket Cloud API error")

	err = NewServerAPIClient().CreateOrUpdateAnnotations(newServerTestContext(t, srv), errorTestAnnotations())
	require.Error(t, err)
	assert.False(t, errors.As(err, &UnexpectedResponseError{}))
	assert.Contains(t, err.Error(), "bitbucket Server API error")
}

func TestAPIClients_SuccessfulResponseDecodeErrorIsKept(t *testing.T) {
	// A 2xx response that can't be decoded is a decode error, not an HTTP error,
	// even when it isn't the status that was expected.
	srv := newTestServer(t, http.StatusNoContent, http.StatusCreated, "not json")

	err := newCloudTestClient(srv).CreateOrUpdateReport(context.Background(), errorTestReport())
	require.Error(t, err)
	assert.False(t, errors.As(err, &UnexpectedResponseError{}))
	assert.Contains(t, err.Error(), "bitbucket Cloud API error")

	err = NewServerAPIClient().CreateOrUpdateReport(newServerTestContext(t, srv), errorTestReport())
	require.Error(t, err)
	assert.False(t, errors.As(err, &UnexpectedResponseError{}))
	assert.Contains(t, err.Error(), "bitbucket Server API error")
}

type pointerBodyError struct{ body []byte }

func (e *pointerBodyError) Error() string { return "api error" }
func (e *pointerBodyError) Body() []byte  { return e.body }

func TestHTTPErrorFromAPIError_MatchesPointerErrors(t *testing.T) {
	resp := &http.Response{StatusCode: http.StatusBadRequest}
	err := &pointerBodyError{body: []byte(apiErrorMessage)}

	respErr, ok := httpErrorFromAPIError(err, resp)

	require.True(t, ok)
	assert.Equal(t, http.StatusBadRequest, respErr.Code)
	assert.Equal(t, []byte(apiErrorMessage), respErr.Body)
}

func TestUnexpectedResponseError_TruncatesLongBody(t *testing.T) {
	body := strings.Repeat("a", maxErrorBodyLen+100)

	msg := UnexpectedResponseError{Code: http.StatusBadGateway, Body: []byte(body)}.Error()

	assert.Contains(t, msg, strings.Repeat("a", maxErrorBodyLen)+"... (100 more bytes)")
	assert.NotContains(t, msg, strings.Repeat("a", maxErrorBodyLen+1))
}
