package main

import (
	"bufio"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/eleven-am/golem/go/internal/integration/testoverlay"
)

func writeVirtualSources(input io.Reader, output io.Writer, overlay testoverlay.Overlay) error {
	reverse := map[string]string{}
	for target, source := range overlay.Replace {
		reverse[filepath.Clean(source)] = target
	}
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		source := filepath.Clean(scanner.Text())
		if target, ok := reverse[source]; ok {
			source = target
		}
		if _, err := fmt.Fprintln(output, source); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func writeExternalSources(output io.Writer, root, listed string, overlay testoverlay.Overlay) error {
	for _, name := range strings.Split(strings.TrimSpace(listed), "\n") {
		if name == "" {
			continue
		}
		target := filepath.Join(root, "go", "runtime", name)
		actual := target
		if replacement, ok := overlay.Replace[target]; ok {
			actual = replacement
		}
		if strings.ContainsAny(target+actual, "\t\r\n") {
			return fmt.Errorf("test source paths contain control characters")
		}
		if _, err := fmt.Fprintf(output, "%s\t%s\n", target, actual); err != nil {
			return err
		}
	}
	return nil
}
