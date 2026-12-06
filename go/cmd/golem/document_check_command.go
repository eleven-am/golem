package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	gql "github.com/eleven-am/golem/go/graphql"
)

func runDocumentCheck(directory string, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("check-documents", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	profilePath := flags.String("profile", "", "backend checking profile")
	requestsPath := flags.String("requests", "", "client request cases")
	jsonOutput := flags.Bool("json", false, "emit versioned JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *profilePath == "" || *requestsPath == "" {
		writeError(stderr, errors.New(usage))
		return 2
	}
	checker, err := readDocumentChecker(directory, *profilePath)
	if err != nil {
		writeError(stderr, err)
		return 2
	}
	encoded, err := readDocumentCheckFile(directory, *requestsPath)
	if err != nil {
		writeError(stderr, err)
		return 2
	}
	batch, err := gql.ParseDocumentCheckBatch(encoded)
	if err != nil {
		writeError(stderr, err)
		return 2
	}
	report, err := checker.CheckBatch(batch)
	if err != nil {
		writeError(stderr, err)
		return 2
	}
	if *jsonOutput {
		err = encodeJSON(stdout, report)
	} else {
		err = writeDocumentCheckReport(stdout, report)
	}
	if err != nil {
		writeError(stderr, err)
		return 1
	}
	if !report.OK() {
		return 1
	}
	return 0
}

func readDocumentChecker(directory, name string) (*gql.DocumentChecker, error) {
	encoded, err := readDocumentCheckFile(directory, name)
	if err != nil {
		return nil, err
	}
	profile, err := gql.ParseDocumentCheckProfile(encoded)
	if err != nil {
		return nil, err
	}
	return gql.NewDocumentCheckerFromProfile(profile)
}

func readDocumentCheckFile(directory, name string) ([]byte, error) {
	if !filepath.IsAbs(name) {
		name = filepath.Join(directory, name)
	}
	file, err := os.Open(name)
	if err != nil {
		return nil, fmt.Errorf("document check file: %w", err)
	}
	defer file.Close()
	const maximum = gql.DocumentCheckMaxBytes
	encoded, err := io.ReadAll(io.LimitReader(file, maximum+1))
	if err != nil {
		return nil, fmt.Errorf("document check file: %w", err)
	}
	if len(encoded) > maximum {
		return nil, fmt.Errorf("document check file exceeds %d bytes", maximum)
	}
	return encoded, nil
}

func writeDocumentCheckReport(writer io.Writer, report gql.DocumentCheckReport) error {
	for _, result := range report.Cases {
		cost := "unknown"
		if result.Cost != nil {
			cost = fmt.Sprint(*result.Cost)
		}
		status := "PASS"
		if !result.OK() {
			status = "FAIL"
		}
		if _, err := fmt.Fprintf(writer, "%s %q cost=%s max=%d\n", status, result.Name, cost, result.MaxComplexity); err != nil {
			return err
		}
		for _, failure := range result.Errors {
			if _, err := fmt.Fprintf(writer, "  %s: %s\n", failure.Extensions["code"], failure.Message); err != nil {
				return err
			}
		}
	}
	return nil
}
