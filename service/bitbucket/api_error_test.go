package bitbucket

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	bbapi "github.com/reviewdog/go-bitbucket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reviewdog/reviewdog"
	"github.com/reviewdog/reviewdog/filter"
	"github.com/reviewdog/reviewdog/proto/rdf"
)

const apiErrorBody = `{"type": "error", "error": {"message": "The summary field cannot contain more than 450 characters"}}`

func newErrorServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(apiErrorBody))
	}))
	t.Cleanup(srv.Close)
	return srv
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

func TestCloudAPIClient_ErrorIncludesResponseBody(t *testing.T) {
	srv := newErrorServer(t)
	cli := NewCloudAPIClientWithConfigurations(srv.Client(), bbapi.ServerConfiguration{URL: srv.URL})

	err := cli.CreateOrUpdateAnnotations(context.Background(), errorTestAnnotations())

	require.Error(t, err)
	var respErr UnexpectedResponseError
	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, http.StatusBadRequest, respErr.Code)
	assert.Contains(t, err.Error(), "The summary field cannot contain more than 450 characters")
}

func TestServerAPIClient_ErrorIncludesResponseBody(t *testing.T) {
	srv := newErrorServer(t)
	ctx, err := BuildServerAPIContext(context.Background(), srv.URL, "", "", "token")
	require.NoError(t, err)

	err = NewServerAPIClient().CreateOrUpdateAnnotations(ctx, errorTestAnnotations())

	require.Error(t, err)
	var respErr UnexpectedResponseError
	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, http.StatusBadRequest, respErr.Code)
	assert.Contains(t, err.Error(), "The summary field cannot contain more than 450 characters")
}
