package parser

import (
	"fmt"
	"io"
	"strings"

	"github.com/reviewdog/reviewdog/diff"
	"github.com/reviewdog/reviewdog/pathutil"
	"github.com/reviewdog/reviewdog/proto/rdf"
)

var _ Parser = &DiffParser{}

// DiffParser is a unified diff parser.
type DiffParser struct {
	strip int
}

// NewDiffParser creates a new DiffParser.
func NewDiffParser(strip int) *DiffParser {
	return &DiffParser{strip: strip}
}

// state data for a diagnostic.
type dstate struct {
	startLine      int
	isInsert       bool
	lastDeletedLen int
	newLines       []string
	originalLines  []string // For Diagnostic.original_output
}

func (d dstate) build(path string, currentLine int) *rdf.Diagnostic {
	drange := &rdf.Range{ // Diagnostic Range
		Start: &rdf.Position{Line: int32(d.startLine)},
		End:   &rdf.Position{Line: int32(currentLine)},
	}
	text := strings.Join(d.newLines, "\n")
	if d.isInsert {
		text += "\n" // Need line-break at the end if it's insertion,
		drange.GetEnd().Line = int32(d.startLine)
		drange.GetEnd().Column = 1
		drange.GetStart().Column = 1
	}
	srange := drange
	if !d.isInsert && len(d.newLines) == 1 && d.newLines[0] == "" {
		// Replacing line(s) with a single empty line produces text == "". Encode
		// the full line content span with columns so reporters replace the line
		// content with "" instead of emitting an empty suggestion block (delete).
		srange = &rdf.Range{
			Start: &rdf.Position{Line: int32(d.startLine), Column: 1},
			End:   &rdf.Position{Line: int32(currentLine), Column: int32(d.lastDeletedLen + 1)},
		}
	}
	return &rdf.Diagnostic{
		Location:       &rdf.Location{Path: path, Range: drange},
		Suggestions:    []*rdf.Suggestion{{Range: srange, Text: text}},
		OriginalOutput: strings.Join(d.originalLines, "\n"),
	}
}

// Parse parses input as unified diff format and return it as diagnostics.
func (p *DiffParser) Parse(r io.Reader) ([]*rdf.Diagnostic, error) {
	filediffs, err := diff.ParseMultiFile(decodeBOM(r))
	if err != nil {
		return nil, fmt.Errorf("fail to parse diff: %w", err)
	}
	var diagnostics []*rdf.Diagnostic
	for _, fdiff := range filediffs {
		path := pathutil.NormalizeDiffPath(fdiff.PathNew, p.strip)
		for _, hunk := range fdiff.Hunks {
			lnum := hunk.StartLineOld - 1
			prevState := diff.LineUnchanged
			state := dstate{}
			emit := func() {
				diagnostics = append(diagnostics, state.build(path, lnum))
				state = dstate{}
			}
			for i, diffLine := range hunk.Lines {
				switch diffLine.Type {
				case diff.LineAdded:
					if i == 0 && hunk.LineLengthOld == 0 {
						lnum++ // An empty old range (-l,0) starts at the line before the insertion.
					}
					state.newLines = append(state.newLines, diffLine.Content)
					state.originalLines = append(state.originalLines, buildOriginalLine(path, diffLine))
					switch prevState {
					case diff.LineUnchanged:
						// Insert.
						state.startLine = lnum + 1
						state.isInsert = true
					case diff.LineDeleted, diff.LineAdded:
						// Do nothing in particular.
					}
				case diff.LineDeleted:
					lnum++
					state.lastDeletedLen = len(diffLine.Content)
					state.originalLines = append(state.originalLines, buildOriginalLine(path, diffLine))
					switch prevState {
					case diff.LineUnchanged:
						state.startLine = lnum
					case diff.LineAdded:
						state.isInsert = false
					case diff.LineDeleted:
						// Do nothing in particular.
					}
				case diff.LineUnchanged:
					switch prevState {
					case diff.LineUnchanged:
						// Do nothing in particular.
					case diff.LineAdded, diff.LineDeleted:
						emit() // Output a diagnostic.
					}
					lnum++
				}
				prevState = diffLine.Type
			}
			if hunk.EOFNewline == diff.LineAdded {
				// Adding a blank line here should prompt an EOF newline
				// to be inserted (rather than a complete blank line).
				// This is known to work with GitHub review suggestions, at least.
				// See https://github.com/reviewdog/reviewdog/pull/1975#issuecomment-2634826110
				// It hasn't yet been tested with other reporters.
				state.newLines = append(state.newLines, "")
				// NOTE: this doesn't handle the case of a deleted eof newline
				// because it's much rarer in practice.
			}
			if state.startLine > 0 {
				emit() // Output a diagnostic at the end of hunk.
			}
		}
	}
	return diagnostics, nil
}

func buildOriginalLine(path string, line *diff.Line) string {
	var (
		lnum int
		mark rune
	)
	switch line.Type {
	case diff.LineAdded:
		mark = '+'
		lnum = line.LnumNew
	case diff.LineDeleted:
		mark = '-'
		lnum = line.LnumOld
	case diff.LineUnchanged:
		mark = ' '
		lnum = line.LnumOld
	}
	return fmt.Sprintf("%s:%d:%s%s", path, lnum, string(mark), line.Content)
}
