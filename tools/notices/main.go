// Command notices writes the licence texts of the third-party code inside Go
// binaries, to be shipped next to them.
//
// The list of modules comes from the binaries themselves. The command fails
// when a licence is missing or is not one that Sky has accepted. It does not
// find a licence that is only in a comment of a source file.
//
// It uses only the standard library: the Snapshot workflow runs it from the
// trusted checkout, without fetching modules.
//
// Usage:
//
//	notices -goroot DIR -modcache DIR -o FILE BINARY...
package main

import (
	"cmp"
	"debug/buildinfo"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"unicode"
)

// ownSource credits data and code in Sky's own source that come from other
// projects. No module lists them, so add an entry here when adding such a file.
const ownSource = `The descriptions of built-in functions and rules embedded in Sky are based on:

- Bazel, https://github.com/bazelbuild/bazel, Apache License 2.0
- starpls, https://github.com/withered-magic/starpls, Apache License 2.0

They were converted to another format and changed for Sky. The Apache License
2.0 is in the LICENSE file next to this one.

The types of the Language Server Protocol in Sky are generated from
https://github.com/microsoft/vscode-languageserver-node, which has this licence:

Copyright (c) Microsoft Corporation

All rights reserved.

MIT License

Permission is hereby granted, free of charge, to any person obtaining a copy of this software and associated documentation
files (the "Software"), to deal in the Software without restriction, including without limitation the rights to use, copy,
modify, merge, publish, distribute, sublicense, and/or sell copies of the Software, and to permit persons to whom the Software
is furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED *AS IS*, WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES
OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS
BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT
OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
`

const separator = "================================================================================"

var (
	licenceFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying|unlicense)`)
	noticeFile  = regexp.MustCompile(`(?i)(^|[_.-])notice|^(patents|copyright|third.?party)`)
	spaces      = regexp.MustCompile(`\s+`)

	// accepted has a phrase of each licence that allows shipping binaries when
	// its text comes with them.
	accepted = []string{
		"Permission is hereby granted, free of charge, to any person obtaining a copy", // MIT
		"Permission to use, copy, modify, and/or distribute this software",             // ISC
		"Permission to use, copy, modify, and distribute this software",                // ISC
		"Redistribution and use in source and binary forms",                            // BSD
		"Apache License Version 2.0",
	}
	refused = []string{"GENERAL PUBLIC LICENSE", "Mozilla Public License", "Commons Clause"}
)

func main() {
	goroot := flag.String("goroot", "", "root of the Go toolchain that built the binaries")
	modcache := flag.String("modcache", "", "module cache the binaries were built from")
	output := flag.String("o", "", "file to write")
	flag.Parse()

	if *goroot == "" || *modcache == "" || *output == "" || flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*goroot, *modcache, *output, flag.Args()); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(goroot, modcache, output string, binaries []string) error {
	var infos []*debug.BuildInfo
	for _, binary := range binaries {
		info, err := buildinfo.ReadFile(binary)
		if err != nil {
			return fmt.Errorf("reading the modules of %s: %w", binary, err)
		}
		infos = append(infos, info)
	}
	text, err := notices(goroot, modcache, infos)
	if err != nil {
		return err
	}
	return os.WriteFile(output, []byte(text), 0o644)
}

// component is something with its own licence files.
type component struct {
	name string
	dir  string
}

func notices(goroot, modcache string, infos []*debug.BuildInfo) (string, error) {
	components := map[component]bool{}
	for _, info := range infos {
		if err := checkToolchain(goroot, info.GoVersion); err != nil {
			return "", err
		}
		components[component{"Go standard library " + info.GoVersion, goroot}] = true
		for _, module := range info.Deps {
			c, err := moduleComponent(modcache, module)
			if err != nil {
				return "", err
			}
			components[c] = true
		}
	}

	// Many modules have the same text, so each text appears once.
	users := map[string][]string{}
	for c := range components {
		texts, err := c.legalTexts(goroot)
		if err != nil {
			return "", err
		}
		for _, text := range texts {
			users[text] = append(users[text], c.name)
		}
	}
	return render(users), nil
}

func checkToolchain(goroot, version string) error {
	data, err := os.ReadFile(filepath.Join(goroot, "VERSION"))
	if err != nil {
		return err
	}
	have, _, _ := strings.Cut(string(data), "\n")
	// The binary's version can be followed by experiments: "go1.27.5 X:name".
	want, _, _ := strings.Cut(version, " ")
	if strings.TrimSpace(have) != want {
		return fmt.Errorf("binary was built with %s, but %s is %s", want, goroot, have)
	}
	return nil
}

func moduleComponent(modcache string, module *debug.Module) (component, error) {
	if module.Replace != nil {
		module = module.Replace
	}
	if module.Version == "" || module.Version == "(devel)" {
		return component{}, fmt.Errorf("%s was built from a local directory, so its licence is unknown", module.Path)
	}
	dir := filepath.Join(modcache, filepath.FromSlash(escape(module.Path))+"@"+escape(module.Version))
	return component{module.Path + " " + module.Version, dir}, nil
}

// escape spells a module path or version as the module cache does.
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsUpper(r) {
			b.WriteByte('!')
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// legalTexts returns the distinct licences and notices of a component. It takes
// those of every directory: a binary does not say which packages it contains.
func (c component) legalTexts(goroot string) ([]string, error) {
	roots := []string{c.dir}
	if c.dir == goroot {
		// The rest of src has tools and tests that are not in the binaries.
		roots = []string{filepath.Join(goroot, "LICENSE"), filepath.Join(goroot, "PATENTS"), filepath.Join(goroot, "src", "vendor")}
	}

	var texts []string
	licensed := false
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := entry.Name()
			if entry.IsDir() {
				if name == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			isLicence := licenceFile.MatchString(name)
			if !entry.Type().IsRegular() || filepath.Ext(name) == ".go" || !isLicence && !noticeFile.MatchString(name) {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			text := strings.TrimSpace(strings.ReplaceAll(string(data), "\r\n", "\n"))
			if isLicence {
				if err := checkLicence(text); err != nil {
					return fmt.Errorf("%s: %w", path, err)
				}
				licensed = licensed || filepath.Dir(path) == c.dir
			}
			if text != "" && !slices.Contains(texts, text) {
				texts = append(texts, text)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.name, err)
		}
	}
	if !licensed {
		return nil, fmt.Errorf("%s has no licence file in %s", c.name, c.dir)
	}
	return texts, nil
}

func checkLicence(text string) error {
	text = strings.ToLower(spaces.ReplaceAllString(text, " "))
	contains := func(phrase string) bool { return strings.Contains(text, strings.ToLower(phrase)) }
	if slices.ContainsFunc(refused, contains) || !slices.ContainsFunc(accepted, contains) {
		return errors.New("check whether this licence allows shipping it in Sky's binaries, then update tools/notices")
	}
	return nil
}

func render(users map[string][]string) string {
	type section struct{ title, text string }
	var sections []section
	for text, names := range users {
		slices.Sort(names)
		sections = append(sections, section{strings.Join(names, "\n"), text})
	}
	slices.SortFunc(sections, func(a, b section) int {
		return cmp.Or(cmp.Compare(a.title, b.title), cmp.Compare(a.text, b.text))
	})

	var b strings.Builder
	b.WriteString("Sky's binaries contain the following third-party software.\n")
	b.WriteString("Not every binary contains all of it.\n\n")
	b.WriteString(ownSource)
	for _, s := range sections {
		fmt.Fprintf(&b, "\n%s\n%s\n%s\n\n%s\n", separator, s.title, separator, s.text)
	}
	return b.String()
}
