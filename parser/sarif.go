package parser

import (
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/haya14busa/go-sarif/sarif"
	"github.com/reviewdog/reviewdog/proto/rdf"
)

var _ Parser = &SarifParser{}

// SarifParser is sarif parser.
type SarifParser struct{}

// NewSarifParser returns a new SarifParser.
func NewSarifParser() Parser {
	return &SarifParser{}
}

func (p *SarifParser) Parse(r io.Reader) ([]*rdf.Diagnostic, error) {
	slf := new(sarif.Sarif)
	if err := json.NewDecoder(decodeBOM(r)).Decode(slf); err != nil {
		return nil, err
	}
	var ds []*rdf.Diagnostic
	basedir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	for _, run := range slf.Runs {
		tool := run.Tool
		driver := tool.Driver
		name := driver.Name
		informationURI := ""
		if driver.InformationURI != nil {
			informationURI = *driver.InformationURI
		}
		baseURIs := run.OriginalURIBaseIDS
		rules := map[string]sarif.ReportingDescriptor{}
		// CodeQL keeps its rules in the query packs, which are tool extensions.
		for _, extension := range tool.Extensions {
			for _, rule := range extension.Rules {
				rules[rule.ID] = rule
			}
		}
		for _, rule := range driver.Rules {
			rules[rule.ID] = rule
		}
		for _, result := range run.Results {
			if isSuppressed(result.Suppressions) || isNotAProblem(result.Kind) {
				continue
			}
			original, err := json.Marshal(result)
			if err != nil {
				return nil, err
			}
			message := getText(result.Message)
			rule := sarif.ReportingDescriptor{}
			ruleID := ""
			if result.RuleID != nil {
				ruleID = *result.RuleID
			}
			rule = rules[ruleID]
			level := ""
			if result.Level != nil {
				level = string(*result.Level)
			} else if rule.DefaultConfiguration != nil && rule.DefaultConfiguration.Level != nil {
				level = string(*rule.DefaultConfiguration.Level)
			}
			suggestionsMap := map[string][]*rdf.Suggestion{}
			for _, fix := range result.Fixes {
				for _, artifactChange := range fix.ArtifactChanges {
					suggestions := []*rdf.Suggestion{}
					path, err := getPath(artifactChange.ArtifactLocation, baseURIs, run.Artifacts, basedir)
					if err != nil {
						// invalid path
						return nil, err
					}
					for _, replacement := range artifactChange.Replacements {
						deletedRegion := replacement.DeletedRegion
						rng := getRdfRange(deletedRegion)
						if rng == nil || replacement.InsertedContent == nil || replacement.InsertedContent.Text == nil {
							// No line information in fix
							continue
						}
						s := &rdf.Suggestion{
							Range: rng,
							Text:  *replacement.InsertedContent.Text,
						}
						suggestions = append(suggestions, s)
					}
					suggestionsMap[filepath.ToSlash(path)] = suggestions
				}
			}

			relatedLocs := []*rdf.RelatedLocation{}
			for _, relLoc := range result.RelatedLocations {
				loc, err := toRDFormatLocation(relLoc, baseURIs, run.Artifacts, basedir)
				if err != nil {
					return nil, err
				}
				// Keep related entries even without a physical location to preserve their
				// messages; RDF cannot represent SARIF logical locations.
				l := &rdf.RelatedLocation{
					Location: loc,
				}
				if relLoc.Message != nil {
					l.Message = getText(*relLoc.Message)
				}
				relatedLocs = append(relatedLocs, l)
			}

			locations := result.Locations
			if len(locations) == 0 {
				locations = []sarif.Location{{}}
			}
			for _, location := range locations {
				var code *rdf.Code
				if ruleID != "" {
					code = &rdf.Code{
						Value: ruleID,
					}
					if rule.HelpURI != nil {
						code.Url = *rule.HelpURI
					}
				}
				loc, err := toRDFormatLocation(location, baseURIs, run.Artifacts, basedir)
				if err != nil {
					return nil, err
				}
				d := &rdf.Diagnostic{
					Message:  message,
					Location: loc,
					Severity: severity(level),
					Source: &rdf.Source{
						Name: name,
						Url:  informationURI,
					},
					Code:             code,
					Suggestions:      suggestionsMap[filepath.ToSlash(loc.GetPath())],
					RelatedLocations: relatedLocs,
					OriginalOutput:   string(original),
				}
				ds = append(ds, d)
			}
		}
	}
	return ds, nil
}

func toRDFormatLocation(location sarif.Location,
	baseURIs map[string]sarif.ArtifactLocation,
	artifacts []sarif.Artifact,
	basedir string,
) (*rdf.Location, error) {
	physicalLocation := location.PhysicalLocation
	if physicalLocation == nil {
		// SARIF locations may contain only logical location information.
		return nil, nil
	}
	artifactLocation := physicalLocation.ArtifactLocation
	loc := sarif.ArtifactLocation{}
	if artifactLocation != nil {
		loc = *artifactLocation
	}
	path, err := getPath(loc, baseURIs, artifacts, basedir)
	if err != nil {
		// invalid path
		return nil, err
	}
	region := sarif.Region{}
	if physicalLocation.Region != nil {
		region = *physicalLocation.Region
	}
	return &rdf.Location{
		Path:  path,
		Range: getRdfRange(region),
	}, nil
}

func getPath(
	l sarif.ArtifactLocation,
	baseURIs map[string]sarif.ArtifactLocation,
	artifacts []sarif.Artifact,
	basedir string,
) (string, error) {
	// SARIF 2.1.0 §3.4.5: an index of -1 (the default) means "not set". An
	// index that does not lead to an artifact location stays unresolved, the
	// same as a location with neither uri nor index, so one malformed
	// location does not fail the whole report.
	if l.URI == nil && l.Index != nil && *l.Index >= 0 && *l.Index < int64(len(artifacts)) {
		if loc := artifacts[*l.Index].Location; loc != nil {
			l = *loc
		}
	}
	uri := ""
	if l.URI != nil {
		uri = *l.URI
	}
	urlBaseID := ""
	if l.URIBaseID != nil {
		urlBaseID = *l.URIBaseID
	}
	// SARIF 2.1.0 §3.14.14 allows a base URI to refer to another base ID.
	// Invalid cycles yield a partially resolved path after at most len(baseURIs) joins.
	for i := 0; i < len(baseURIs); i++ {
		if u, err := url.Parse(uri); err == nil && u.IsAbs() {
			break
		}
		base := baseURIs[urlBaseID]
		if base.URI != nil && *base.URI != "" {
			rel := uri
			if _, err := url.Parse(rel); err != nil && !strings.HasPrefix(rel, "file:") {
				// A plain path such as "100%.go" (see uriPath) is escaped so
				// that it can be joined; uriPath decodes it again.
				rel = (&url.URL{Path: rel}).String()
			}
			if u, err := url.JoinPath(*base.URI, rel); err == nil {
				uri = u
			}
		}
		if base.URIBaseID == nil {
			break
		}
		urlBaseID = *base.URIBaseID
	}
	path := trimDriveLetterSlash(uriPath(uri))
	if relpath, err := filepath.Rel(basedir, path); err == nil {
		path = relpath
	}
	return path, nil
}

// uriPath returns the file path a SARIF artifact URI refers to.
//
// SARIF requires artifact URIs to be valid URI references, but some tools
// (gosec, for example) write a relative path as is. Such a path can hold
// characters that are special in a URI: "100%.go" is not a valid reference,
// and in "C#/a.go" or "a?b.go" the "#" and "?" would start a fragment or a
// query. A relative reference never carries a meaningful fragment or query
// here, so they are kept as part of the path, and so is a reference that does
// not parse at all.
func uriPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return strings.TrimPrefix(uri, "file://")
	}
	if u.Scheme != "" || u.Host != "" {
		return u.Path
	}
	path := u.Path
	if u.RawQuery != "" || u.ForceQuery {
		path += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		path += "#" + u.Fragment
	}
	return path
}

// trimDriveLetterSlash drops the leading slash that url.Parse leaves in front
// of a Windows drive letter: file:///C:/work/a.go has the path "/C:/work/a.go",
// which filepath.Rel cannot compare with a Windows working directory.
func trimDriveLetterSlash(path string) string {
	if len(path) >= 3 && path[0] == '/' && path[2] == ':' &&
		(path[1] >= 'A' && path[1] <= 'Z' || path[1] >= 'a' && path[1] <= 'z') &&
		(len(path) == 3 || path[3] == '/') {
		return path[1:]
	}
	return path
}

// isSuppressed reports whether a SARIF result should be skipped because the
// tool already accepted a suppression for it. Per SARIF 2.1.0 §3.35.3, a
// Suppression's status defaults to "accepted" when the property is absent;
// only "rejected" and "underReview" indicate the suppression is not honored.
func isSuppressed(suppressions []sarif.Suppression) bool {
	for _, s := range suppressions {
		if s.Status == nil || *s.Status == sarif.Accepted {
			return true
		}
	}
	return false
}

// isNotAProblem reports whether a SARIF result only records that a rule
// passed or did not apply to the analysis target. Per SARIF 2.1.0 §3.27.9,
// such results ("pass" and "notApplicable") do not describe a problem, so
// there is nothing to report for them.
func isNotAProblem(kind *sarif.ResultKind) bool {
	return kind != nil && (*kind == sarif.Pass || *kind == sarif.NotApplicable)
}

func getText(msg sarif.Message) string {
	text := ""
	if msg.Text != nil {
		text = *msg.Text
	}
	if msg.Markdown != nil {
		text = *msg.Markdown
	}
	return text
}

// convert SARIF Region to RDF Range
//
// * Supported SARIF: Line + Column Text region
// * Not supported SARIF: Offset + Length Text region ("charOffset", "charLength"), Binary region
//
// example text:
//
//	abc\n
//	def\n
//
// region: "abc"
// SARIF: { "startLine": 1 }
//
//	= { "startLine": 1, "startColumn": 1, "endLine": 1, "endColumn": null }
//
// -> RDF: { "start": { "line": 1 } }
//
// region: "bc"
// SARIF: { "startLine": 1, "startColumn": 2 }
//
//	= { "startLine": 1, "startColumn": 2, "endLine": 1, "endColumn": null }
//
// -> RDF: { "start": { "line": 1, "column": 2 }, "end": { "line": 1 } }
//
// region: "a"
// SARIF: { "startLine": 1, "endColumn": 2 }
//
//	= { "startLine": 1, "startColumn": 1, "endLine": 1, "endColumn": 2 }
//
// -> RDF: { "start": { "line": 1 }, "end": { "column": 2 } }
//
//	= { "start": { "line": 1 }, "end": { "line": 1, "column": 2 } }
//
// region: "b"
// SARIF: { "startLine": 1, "startColumn": 2, "endColumn": 3 }
//
//	= { "startLine": 1, "startColumn": 2, "endLine": 1, "endColumn": 3 }
//
// -> RDF: { "start": { "line": 1, "column": 2 }, "end": { "column": 3 } }
//
//	= { "start": { "line": 1, "column": 2 }, "end": { "line": 1, column": 3 } }
//
// region: "abc\ndef"
// SARIF: { "startLine": 1, "endLine": 2 }
//
//	= { "startLine": 1, "startColumn": 1, "endLine": 2, "endColumn": null }
//
// -> RDF: { "start": { "line": 1 }, "end": { "line": 2 } }
//
// region: "abc\n"
// SARIF: { "startLine": 1, "endLine": 2, "endColumn": 1 }
//
//	= { "startLine": 1, "startColumn": 1, "endLine": 2, "endColumn": 1 }
//
// -> RDF: { "start": { "line": 1 }, "end": { "line": 2, "column": 1 } }
//
// zero width region: "{■}abc"
// SARIF: { "startLine": 1, "endColumn": 1 }
//
//	= { "startLine": 1, "startColumn": 1, "endLine": 1, "endColumn": 1 }
//
// -> RDF: { "start": { "line": 1, "column": 1 } }
//
//	= { "start": { "line": 1, "column": 1 }, "end": { "line": 1, "column": 1 } }
func getRdfRange(r sarif.Region) *rdf.Range {
	if r.StartLine == nil {
		// No line information
		return nil
	}
	startLine := *r.StartLine
	var startColumn int64 = 1 // default value of startColumn in SARIF is 1
	if r.StartColumn != nil {
		startColumn = *r.StartColumn
	}
	endLine := startLine // default value of endLine in SARIF is startLine
	if r.EndLine != nil {
		endLine = *r.EndLine
	}
	var endColumn int64 = 0 // default value of endColumn in SARIF is null (that means EOL)
	if r.EndColumn != nil {
		endColumn = *r.EndColumn
	}
	var end *rdf.Position
	if startLine == endLine && startColumn == endColumn {
		// zero width region
		end = &rdf.Position{
			Line:   int32(endLine),
			Column: int32(endColumn),
		}
	} else {
		// not zero width region
		if startColumn == 1 {
			// startColumn = 1 is default value, then omit it from result
			startColumn = 0
		}
		if startLine != endLine {
			// when multi line region, End property must be provided
			end = &rdf.Position{
				Line:   int32(endLine),
				Column: int32(endColumn),
			}
		} else {
			// when single line region
			if startColumn == 0 && endColumn == 0 {
				// if single whole line region, no End properties are needed
			} else {
				// otherwise, End property is needed
				end = &rdf.Position{
					Line:   int32(endLine),
					Column: int32(endColumn),
				}
			}
		}
	}
	rng := &rdf.Range{
		Start: &rdf.Position{
			Line:   int32(startLine),
			Column: int32(startColumn),
		},
		End: end,
	}
	return rng
}
