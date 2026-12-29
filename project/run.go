package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/reviewdog/reviewdog"
	"github.com/reviewdog/reviewdog/diff"
	"github.com/reviewdog/reviewdog/filter"
	"github.com/reviewdog/reviewdog/parser"
	"github.com/reviewdog/reviewdog/proto/rdf"
)

// RunAndParse runs commands and parse results. Returns map of tool name to check results.
func RunAndParse(ctx context.Context, conf *Config, runners map[string]bool, defaultLevel string, teeMode bool) (*reviewdog.ResultMap, error) {
	var results reviewdog.ResultMap
	// environment variables for each commands
	envs := filteredEnviron()
	cmdBuilder := newCmdBuilder(envs, teeMode)
	var usedRunners []string
	var g errgroup.Group
	semaphoreNum := runtime.NumCPU()
	if teeMode {
		semaphoreNum = 1
	}
	semaphore := make(chan int, semaphoreNum)
	for key, runner := range conf.Runner {
		runner := runner
		runnerName := getRunnerName(key, runner)
		if len(runners) != 0 && !runners[runnerName] {
			continue // Skip this runner.
		}
		usedRunners = append(usedRunners, runnerName)
		semaphore <- 1
		log.Printf("reviewdog: [start] runner=%s", runnerName)
		fname := runner.Format
		if fname == "" && len(runner.Errorformat) == 0 {
			fname = runnerName
		}
		opt := &parser.Option{FormatName: fname, Errorformat: runner.Errorformat}
		p, err := parser.New(opt)
		if err != nil {
			return nil, err
		}
		cmd, stdout, stderr, err := cmdBuilder.build(ctx, runner.Cmd)
		if err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, fmt.Errorf("fail to start command: %w", err)
		}
		g.Go(func() error {
			defer func() { <-semaphore }()
			diagnostics, err := parseRunnerOutput(p, stdout, stderr)
			if err != nil {
				return err
			}
			level := runner.Level
			if level == "" {
				level = defaultLevel
			}
			cmdErr := cmd.Wait()
			results.Store(runnerName, &reviewdog.Result{
				Name:        runnerName,
				Level:       level,
				Diagnostics: diagnostics,
				CmdErr:      cmdErr,
			})
			msg := fmt.Sprintf("reviewdog: [finish] runner=%s", runnerName)
			if cmdErr != nil {
				msg += fmt.Sprintf("\terror=%v", cmdErr)
			}
			log.Println(msg)
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, fmt.Errorf("fail to run reviewdog: %w", err)
	}
	if err := checkUnknownRunner(runners, usedRunners); err != nil {
		return nil, err
	}
	return &results, nil
}

// Run runs reviewdog tasks based on Config.
func Run(ctx context.Context, conf *Config, runners map[string]bool, c reviewdog.CommentService, d reviewdog.DiffService,
	teeMode bool, filterMode filter.Mode, failLevel reviewdog.FailLevel) error {
	results, err := RunAndParse(ctx, conf, runners, "", teeMode) // Level is not used.
	if err != nil {
		return err
	}
	if results.Len() == 0 {
		return nil
	}

	b, err := d.Diff(ctx)
	if err != nil {
		return err
	}
	filediffs, err := diff.ParseMultiFile(bytes.NewReader(b))
	if err != nil {
		return err
	}

	// RDJSON and SARIF reports are single JSON documents, so write them after the last runner.
	var document reviewdog.BulkCommentService
	switch writer := c.(type) {
	case *reviewdog.RDJSONCommentWriter, *reviewdog.SARIFCommentWriter:
		document = writer.(reviewdog.BulkCommentService)
		c = struct{ reviewdog.CommentService }{writer} // hides Flush from RunFromResult
	}

	var errs []error
	results.Range(func(toolname string, result *reviewdog.Result) {
		if err := result.CheckUnexpectedFailure(); err != nil {
			errs = append(errs, err)
		}
		if ncs, ok := c.(reviewdog.NamedCommentService); ok {
			ncs.SetTool(toolname, result.Level)
		}
		// Note: CommentService shouldn't be run concurrently with different tool.
		if err := reviewdog.RunFromResult(ctx, c, result.Diagnostics, filediffs, d.Strip(), toolname, filterMode, failLevel); err != nil {
			errs = append(errs, err)
		}
	})
	if document != nil {
		errs = append(errs, document.Flush(ctx))
	}
	return errors.Join(errs...)
}

var secretEnvs = [...]string{
	"REVIEWDOG_GITHUB_API_TOKEN",
	"REVIEWDOG_GITLAB_API_TOKEN",
	"REVIEWDOG_TOKEN",
}

func filteredEnviron() []string {
	for _, name := range secretEnvs {
		defer func(name, value string) {
			if value != "" {
				os.Setenv(name, value)
			}
		}(name, os.Getenv(name))
		os.Unsetenv(name)
	}
	return os.Environ()
}

func checkUnknownRunner(specifiedRunners map[string]bool, usedRunners []string) error {
	if len(specifiedRunners) == 0 {
		return nil
	}
	for _, r := range usedRunners {
		delete(specifiedRunners, r)
	}
	var rs []string
	for r := range specifiedRunners {
		rs = append(rs, r)
	}
	if len(specifiedRunners) != 0 {
		return fmt.Errorf("runner not found: [%s]", strings.Join(rs, ","))
	}
	return nil
}

func getRunnerName(key string, runner *Runner) string {
	if runner.Name != "" {
		return runner.Name
	}
	return key
}

// drainReadersConcurrently reads all readers concurrently into memory buffers to prevent deadlocks.
// If we read stdout and stderr sequentially:
// 1. huge stderr can block the process (pipe buffer fills up)
// 2. stdout doesn't close until the process finishes
// 3. we can't read stderr until stdout is closed <- deadlock
func drainReadersConcurrently(readers ...io.Reader) ([]*bytes.Buffer, error) {
	bufs := make([]*bytes.Buffer, len(readers))
	var g errgroup.Group
	for i, r := range readers {
		i, r := i, r
		b := &bytes.Buffer{}
		bufs[i] = b
		g.Go(func() error {
			_, err := io.Copy(b, r)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return bufs, nil
}

func concurrentMultiReader(readers ...io.Reader) io.Reader {
	pr, pw := io.Pipe()

	go func() {
		bufs, err := drainReadersConcurrently(readers...)
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		for _, b := range bufs {
			if _, err := io.Copy(pw, b); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
		}
		_ = pw.Close()
	}()

	return pr
}

func parseRunnerOutput(p parser.Parser, stdout, stderr io.Reader) ([]*rdf.Diagnostic, error) {
	if sp, ok := p.(parser.StreamParser); ok {
		bufs, err := drainReadersConcurrently(stdout, stderr)
		if err != nil {
			return nil, err
		}
		return sp.ParseStreams(bufs[0], bufs[1])
	}
	return p.Parse(concurrentMultiReader(stdout, stderr))
}
