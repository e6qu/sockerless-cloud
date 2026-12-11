//go:build ignore

// gen-aws-partitions writes simulator-aws/aws_partitions_vendored.json: the
// partitions model, internal/endpoints/awsrulesfn/partitions.json, of the
// github.com/aws/aws-sdk-go-v2 module simulator-aws/sdk-tests requires. The
// SDKs resolve a Region's partition from this file, so the simulator builds
// its ARNs from the same copy the tests' SDK reads. With -check it writes
// nothing and fails when the vendored copy differs from that module's.
//
// Run from the repository root:
//
//	go run scripts/gen-aws-partitions.go [-check]
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	module   = "github.com/aws/aws-sdk-go-v2"
	goMod    = "simulator-aws/sdk-tests/go.mod"
	inModule = "internal/endpoints/awsrulesfn/partitions.json"
	out      = "simulator-aws/aws_partitions_vendored.json"
)

func main() {
	check := flag.Bool("check", false, "fail when the vendored copy differs instead of writing it")
	flag.Parse()
	if err := run(*check); err != nil {
		fmt.Fprintln(os.Stderr, "gen-aws-partitions:", err)
		os.Exit(1)
	}
}

func run(check bool) error {
	version, err := requiredVersion()
	if err != nil {
		return err
	}
	cmd := exec.Command("go", "mod", "download", "-json", module+"@"+version)
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("go mod download %s@%s: %v: %s", module, version, err, stderr.String())
	}
	var downloaded struct{ Dir, Error string }
	if err := json.Unmarshal(raw, &downloaded); err != nil {
		return fmt.Errorf("go mod download %s@%s: %v", module, version, err)
	}
	if downloaded.Error != "" || downloaded.Dir == "" {
		return fmt.Errorf("go mod download %s@%s: %s", module, version, downloaded.Error)
	}
	want, err := os.ReadFile(filepath.Join(downloaded.Dir, inModule))
	if err != nil {
		return err
	}
	// The repository's end-of-file hook ends every text file with a newline.
	if !bytes.HasSuffix(want, []byte("\n")) {
		want = append(want, '\n')
	}
	if !check {
		return os.WriteFile(out, want, 0o644)
	}
	have, err := os.ReadFile(out)
	if err != nil {
		return err
	}
	if !bytes.Equal(have, want) {
		return fmt.Errorf("%s differs from %s of %s@%s; run go run scripts/gen-aws-partitions.go", out, inModule, module, version)
	}
	return nil
}

// requiredVersion reads the version of module that goMod's require block names.
func requiredVersion() (string, error) {
	f, err := os.Open(goMod)
	if err != nil {
		return "", err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(scanner.Text()), "require "))
		if len(fields) >= 2 && fields[0] == module {
			return fields[1], nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("%s requires no %s", goMod, module)
}
