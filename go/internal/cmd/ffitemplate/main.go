// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

// ffitemplate checks that pkg/driver.go is the driverbase-go FFI template at
// the go.mod pin plus the documented local patch in pkg/driver_local.patch.
// Run from go/. It renders the template with the data upstream ffitemplate
// derives for this module and formats it with gofmt (the upstream generator
// runs goimports; the template's imports are already complete). See
// docs/sdlc/changes/driverbase-ffi-655/spec.md.
//
//	go run ./internal/cmd/ffitemplate            # check
//	go run ./internal/cmd/ffitemplate -update    # rewrite the patch after an intended edit
//
// Without -template it fetches ffitemplate/_tmpl/driver.go.tmpl at the pinned
// driverbase-go commit with git.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"
)

const (
	driverbaseModule = "github.com/adbc-drivers/driverbase-go/driverbase"
	driverbaseRepo   = "https://github.com/adbc-drivers/driverbase-go.git"
	templatePath     = "ffitemplate/_tmpl/driver.go.tmpl"
	generated        = "pkg/driver.go"
	localPatch       = "pkg/driver_local.patch"
)

// The values upstream ffitemplate/main.go derives from `-prefix Redis
// -driver go`: the package name/path from go/packages and the default
// NewDriver constructor.
type tmplData struct {
	Driver, DriverImport, DriverPackage             string
	Prefix, PrefixLower, PrefixUpper, PrefixNoCamel string
}

var data = tmplData{
	Driver:        "redis.NewDriver",
	DriverImport:  "github.com/adbc-drivers/redis/go",
	DriverPackage: "redis",
	Prefix:        "Redis",
	PrefixLower:   "redis",
	PrefixUpper:   "REDIS",
	PrefixNoCamel: "Redis",
}

func main() {
	update := flag.Bool("update", false, "rewrite "+localPatch+" from the current "+generated)
	tmplFile := flag.String("template", "", "driver.go.tmpl from a driverbase-go checkout at the go.mod pin (default: fetch it)")
	flag.Parse()

	pin, err := driverbasePin("go.mod")
	must(err)
	var source []byte
	if *tmplFile != "" {
		source, err = os.ReadFile(*tmplFile)
	} else {
		source, err = fetchTemplate(pin)
	}
	must(err)
	rendered, err := render(source)
	must(err)

	work, err := os.MkdirTemp("", "ffitemplate-*")
	must(err)
	defer os.RemoveAll(work)
	for _, dir := range []string{"template", "local"} {
		must(os.MkdirAll(filepath.Join(work, dir), 0o755))
	}
	must(os.WriteFile(filepath.Join(work, "template", "driver.go"), rendered, 0o644))
	local, err := os.ReadFile(generated)
	must(err)

	if *update {
		must(os.WriteFile(filepath.Join(work, "local", "driver.go"), local, 0o644))
		cmd := exec.Command("git", "diff", "--no-index", "--no-prefix", "--no-color", "--no-ext-diff", "template/driver.go", "local/driver.go")
		cmd.Dir = work
		out, err := cmd.Output()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
			if err == nil {
				fail("%s already equals the template at %s; delete %s instead", generated, pin, localPatch)
			}
			fail("git diff: %v", err)
		}
		// Drop the index line: blob hashes change with every edit.
		out = regexp.MustCompile(`(?m)^index [0-9a-f]+\.\.[0-9a-f]+.*\n`).ReplaceAll(out, nil)
		must(os.WriteFile(localPatch, out, 0o644))
		fmt.Printf("wrote %s against driverbase-go %s\n", localPatch, pin)
		return
	}

	patch, err := filepath.Abs(localPatch)
	must(err)
	cmd := exec.Command("git", "apply", "-p1", patch)
	cmd.Dir = filepath.Join(work, "template")
	if out, err := cmd.CombinedOutput(); err != nil {
		fail("%s does not apply to the template at driverbase-go %s:\n%s\nRebase the local additions, then run with -update.", localPatch, pin, out)
	}
	expected, err := os.ReadFile(filepath.Join(work, "template", "driver.go"))
	must(err)
	if !bytes.Equal(expected, local) {
		must(os.WriteFile(filepath.Join(work, "local", "driver.go"), local, 0o644))
		cmd := exec.Command("git", "diff", "--no-index", "--no-prefix", "--no-color", "--no-ext-diff", "template/driver.go", "local/driver.go")
		cmd.Dir = work
		out, _ := cmd.Output()
		fail("%s differs from the template at driverbase-go %s plus %s:\n%s\nDocument intended local additions and run with -update; never drop them by regenerating.", generated, pin, localPatch, out)
	}
	fmt.Printf("%s = driverbase-go %s template + %s\n", generated, pin, localPatch)
}

// driverbasePin returns the commit of the required driverbase pseudo-version.
func driverbasePin(gomod string) (string, error) {
	text, err := os.ReadFile(gomod)
	if err != nil {
		return "", err
	}
	m := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(driverbaseModule) + `\s+v\S*-([0-9a-f]{12})\s*$`).FindSubmatch(text)
	if m == nil {
		return "", fmt.Errorf("%s: no pseudo-version requirement for %s", gomod, driverbaseModule)
	}
	return string(m[1]), nil
}

func fetchTemplate(pin string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "driverbase-go-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	for _, args := range [][]string{
		{"clone", "--quiet", "--filter=blob:none", "--no-checkout", driverbaseRepo, dir},
		{"-C", dir, "checkout", "--quiet", pin, "--", templatePath},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	return os.ReadFile(filepath.Join(dir, templatePath))
}

func render(source []byte) ([]byte, error) {
	t, err := template.New("gen").Parse(string(source))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	// Upstream's preamble names the template by its -in relative path.
	fmt.Fprintf(&buf, "// Code generated by %s. DO NOT EDIT.\n\n", filepath.Join("./_tmpl", "driver.go.tmpl"))
	if err := t.Execute(&buf, data); err != nil {
		return nil, err
	}
	return format.Source(buf.Bytes())
}

func must(err error) {
	if err != nil {
		fail("%v", err)
	}
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "ffitemplate: "+format+"\n", args...)
	os.Exit(1)
}
